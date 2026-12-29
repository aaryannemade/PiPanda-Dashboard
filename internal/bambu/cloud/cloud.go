// Package cloud is the Bambu Lab cloud HTTP API: login, printers and print
// history. The API is undocumented; the flow follows the OpenBambuAPI project
// and Home Assistant's ha-bambulab integration.
package cloud

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"git.hellish.dev/adg/pipanda-dashboard/internal/fetch"
)

var (
	// ErrCloudflare is a challenge or block page. A plain HTTP client cannot
	// get past it.
	ErrCloudflare         = errors.New("cloudflare blocked the request")
	ErrInvalidCredentials = errors.New("invalid credentials")
	// ErrCodeExpired means the login code was too old and a new one was sent.
	ErrCodeExpired   = errors.New("login code expired")
	ErrCodeIncorrect = errors.New("login code incorrect")
	ErrUnexpected    = errors.New("unexpected cloud response")
	ErrUnreachable   = errors.New("cloud unreachable")
)

type Region string

const (
	Global Region = "global"
	China  Region = "china"
)

// Endpoints are the hosts of one region.
type Endpoints struct{ API, Web, SMS, MQTT string }

// ForRegion returns the hosts for a region. In China the SMS endpoint lives on
// the website host.
func ForRegion(r Region) Endpoints {
	if r == China {
		return Endpoints{"https://api.bambulab.cn", "https://bambulab.cn", "https://bambulab.cn/api", "ssl://cn.mqtt.bambulab.com:8883"}
	}
	return Endpoints{"https://api.bambulab.com", "https://bambulab.com", "https://api.bambulab.com", "ssl://us.mqtt.bambulab.com:8883"}
}

// Cloudflare rejects clients that do not look like Bambu's network agent, so
// these are the headers Orca Slicer sends. The version matters: 01.09.05.01 is
// let through at login and then blocked on the authenticated endpoints.
const agentVersion = "02.03.00.62"

var agentHeaders = map[string]string{
	"User-Agent":            "bambu_network_agent/" + agentVersion,
	"X-BBL-Client-Name":     "OrcaSlicer",
	"X-BBL-Client-Type":     "slicer",
	"X-BBL-Client-Version":  agentVersion,
	"X-BBL-Language":        "en-US",
	"X-BBL-OS-Type":         "linux",
	"X-BBL-OS-Version":      "6.2.0",
	"X-BBL-Agent-Version":   agentVersion,
	"X-BBL-Executable-info": "{}",
	"X-BBL-Agent-OS-Type":   "linux",
	"Accept":                "application/json",
}

const (
	jsonLimit  = 1 << 20
	imageLimit = 4 << 20
)

type Client struct {
	Endpoints Endpoints
	HTTP      *http.Client
}

func New(endpoints Endpoints) *Client {
	return &Client{endpoints, &http.Client{Timeout: 30 * time.Second, CheckRedirect: fetch.Redirects(3)}}
}

type reply struct {
	status int
	body   []byte
	token  string
}

func (r reply) ok() bool { return r.status >= 200 && r.status < 300 }

func (c *Client) send(ctx context.Context, method, target string, payload any, bearer string, limit int64) (reply, error) {
	var body bytes.Buffer
	if payload != nil {
		if err := json.NewEncoder(&body).Encode(payload); err != nil {
			return reply{}, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, target, &body)
	if err != nil {
		return reply{}, ErrUnexpected
	}
	for name, value := range agentHeaders {
		req.Header.Set(name, value)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return reply{}, ErrUnreachable
	}
	defer res.Body.Close()
	data, err := fetch.ReadAll(res.Body, limit)
	if errors.Is(err, fetch.ErrTooLarge) {
		return reply{}, ErrUnexpected
	} else if err != nil {
		return reply{}, ErrUnreachable
	}
	if (res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusTooManyRequests) &&
		bytes.Contains(bytes.ToLower(data), []byte("cloudflare")) {
		return reply{}, ErrCloudflare
	}
	out := reply{status: res.StatusCode, body: data}
	for _, cookie := range res.Cookies() {
		if cookie.Name == "token" {
			out.token = cookie.Value
		}
	}
	return out, nil
}

// Outcome is the result of a password login. Exactly one field is set.
type Outcome struct {
	Token string
	// CodeRequired means the cloud has already sent a login code. Asking for
	// one again would send a second.
	CodeRequired bool
	TFAKey       string
}

func (c *Client) Login(ctx context.Context, account, password string) (Outcome, error) {
	res, err := c.send(ctx, http.MethodPost, c.Endpoints.API+"/v1/user-service/user/login",
		map[string]string{"account": account, "password": password, "apiError": ""}, "", jsonLimit)
	if err != nil {
		return Outcome{}, err
	}
	if res.status == http.StatusUnauthorized || res.status == http.StatusBadRequest {
		return Outcome{}, ErrInvalidCredentials
	}
	if !res.ok() {
		return Outcome{}, ErrUnreachable
	}
	var body struct {
		AccessToken fetch.Text `json:"accessToken"`
		LoginType   fetch.Text `json:"loginType"`
		TFAKey      fetch.Text `json:"tfaKey"`
	}
	if json.Unmarshal(res.body, &body) != nil {
		return Outcome{}, ErrUnexpected
	}
	switch {
	case body.AccessToken != "":
		return Outcome{Token: string(body.AccessToken)}, nil
	case body.LoginType == "verifyCode":
		return Outcome{CodeRequired: true}, nil
	case body.LoginType == "tfa" && body.TFAKey != "":
		return Outcome{TFAKey: string(body.TFAKey)}, nil
	}
	return Outcome{}, ErrUnexpected
}

// RequestCode sends a fresh login code by email, or by SMS for phone accounts.
func (c *Client) RequestCode(ctx context.Context, account string) error {
	target := c.Endpoints.SMS + "/v1/user-service/user/sendsmscode"
	payload := map[string]string{"phone": account, "type": "codeLogin"}
	if strings.Contains(account, "@") {
		target = c.Endpoints.API + "/v1/user-service/user/sendemail/code"
		payload = map[string]string{"email": account, "type": "codeLogin"}
	}
	res, err := c.send(ctx, http.MethodPost, target, payload, "", jsonLimit)
	if err != nil {
		return err
	}
	if !res.ok() {
		return ErrUnreachable
	}
	return nil
}

func (c *Client) LoginWithCode(ctx context.Context, account, code string) (string, error) {
	res, err := c.send(ctx, http.MethodPost, c.Endpoints.API+"/v1/user-service/user/login",
		map[string]string{"account": account, "code": code}, "", jsonLimit)
	if err != nil {
		return "", err
	}
	var body struct {
		AccessToken fetch.Text `json:"accessToken"`
		Code        fetch.Int  `json:"code"`
	}
	if json.Unmarshal(res.body, &body) != nil {
		return "", ErrUnexpected
	}
	if res.status == http.StatusBadRequest {
		switch body.Code.Value {
		case 1:
			// The cloud does not resend on its own.
			_ = c.RequestCode(ctx, account)
			return "", ErrCodeExpired
		case 2:
			return "", ErrCodeIncorrect
		}
		return "", ErrUnexpected
	}
	if !res.ok() {
		return "", ErrUnreachable
	}
	if body.AccessToken == "" {
		return "", ErrUnexpected
	}
	return string(body.AccessToken), nil
}

// LoginWithTFA finishes an authenticator login. This endpoint is on the website
// host and returns the token in a cookie.
func (c *Client) LoginWithTFA(ctx context.Context, key, code string) (string, error) {
	res, err := c.send(ctx, http.MethodPost, c.Endpoints.Web+"/api/sign-in/tfa",
		map[string]string{"tfaKey": key, "tfaCode": code}, "", jsonLimit)
	if err != nil {
		return "", err
	}
	if !res.ok() {
		return "", ErrInvalidCredentials
	}
	if res.token == "" {
		return "", ErrUnexpected
	}
	return res.token, nil
}

// MQTTUsername is `u_<uid>`. Older tokens are JWTs that carry it; for newer
// ones it has to be looked up.
func (c *Client) MQTTUsername(ctx context.Context, token string) (string, error) {
	if name, _ := jwtClaims(token); name != "" {
		return name, nil
	}
	res, err := c.send(ctx, http.MethodGet, c.Endpoints.API+"/v1/design-user-service/my/preference", nil, token, jsonLimit)
	if err != nil {
		return "", err
	}
	if !res.ok() {
		return "", ErrInvalidCredentials
	}
	var body struct {
		UID fetch.Int `json:"uid"`
	}
	if json.Unmarshal(res.body, &body) != nil || !body.UID.Valid {
		return "", ErrUnexpected
	}
	return fmt.Sprintf("u_%d", body.UID.Value), nil
}

// TokenExpiry reads the expiry from a JWT token. Other tokens last about three
// months from issue.
func TokenExpiry(token string, now time.Time) time.Time {
	if _, expiry := jwtClaims(token); !expiry.IsZero() {
		return expiry
	}
	return now.AddDate(0, 0, 90)
}

func jwtClaims(token string) (string, time.Time) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", time.Time{}
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", time.Time{}
	}
	var claims struct {
		Username fetch.Text `json:"username"`
		Expiry   fetch.Int  `json:"exp"`
	}
	if json.Unmarshal(raw, &claims) != nil {
		return "", time.Time{}
	}
	var expiry time.Time
	if claims.Expiry.Value > 0 {
		expiry = time.Unix(claims.Expiry.Value, 0)
	}
	return string(claims.Username), expiry
}

type Device struct {
	Serial, Name, Model string
	Online              bool
	// AccessCode is also the password for the printer's local MQTT broker.
	AccessCode string
}

func (c *Client) Devices(ctx context.Context, token string) ([]Device, error) {
	res, err := c.send(ctx, http.MethodGet, c.Endpoints.API+"/v1/iot-service/api/user/bind", nil, token, jsonLimit)
	if err != nil {
		return nil, err
	}
	if !res.ok() {
		return nil, ErrInvalidCredentials
	}
	var body struct {
		// Null for an account without printers; absent means a changed API.
		Devices json.RawMessage `json:"devices"`
	}
	if json.Unmarshal(res.body, &body) != nil || body.Devices == nil {
		return nil, ErrUnexpected
	}
	var list []struct {
		ID         fetch.Text `json:"dev_id"`
		Name       fetch.Text `json:"name"`
		Online     any        `json:"online"`
		Product    fetch.Text `json:"dev_product_name"`
		AccessCode fetch.Text `json:"dev_access_code"`
	}
	if json.Unmarshal(body.Devices, &list) != nil {
		return nil, ErrUnexpected
	}
	devices := make([]Device, 0, len(list))
	for _, d := range list {
		if d.ID == "" {
			continue
		}
		online, _ := d.Online.(bool)
		devices = append(devices, Device{
			Serial: string(d.ID), Name: string(d.Name), Model: string(d.Product), Online: online,
			// The API returns this with a trailing newline.
			AccessCode: strings.TrimSpace(string(d.AccessCode)),
		})
	}
	return devices, nil
}

// Task is one print from the account's history. It is the only source for the
// plate image and model name; the printer reports neither.
type Task struct {
	ID          int64
	Title       string
	DesignTitle string
	// CoverURL is presigned and expires after 30 minutes, so the image has to
	// be downloaded here rather than linked.
	CoverURL string
}

// LatestTask returns nil when the printer has no usable history.
func (c *Client) LatestTask(ctx context.Context, token, serial string) (*Task, error) {
	target := c.Endpoints.API + "/v1/user-service/my/tasks?deviceId=" + url.QueryEscape(serial) + "&limit=1"
	res, err := c.send(ctx, http.MethodGet, target, nil, token, jsonLimit)
	if err != nil {
		return nil, err
	}
	if res.status == http.StatusUnauthorized {
		return nil, ErrInvalidCredentials
	}
	if !res.ok() {
		return nil, ErrUnexpected
	}
	var body struct {
		Hits []struct {
			ID          fetch.Int  `json:"id"`
			Title       fetch.Text `json:"title"`
			DesignTitle fetch.Text `json:"designTitle"`
			Cover       fetch.Text `json:"cover"`
		} `json:"hits"`
	}
	if json.Unmarshal(res.body, &body) != nil {
		return nil, ErrUnexpected
	}
	if len(body.Hits) == 0 || body.Hits[0].Cover == "" || !body.Hits[0].ID.Valid {
		return nil, nil
	}
	hit := body.Hits[0]
	return &Task{hit.ID.Value, string(hit.Title), string(hit.DesignTitle), string(hit.Cover)}, nil
}

// Profile is the subtitle for a job. The title usually repeats the job name, so
// the model name wins and duplicates are dropped.
func (t *Task) Profile(job string) string {
	candidate := t.DesignTitle
	if candidate == "" {
		candidate = t.Title
	}
	if strings.TrimSpace(candidate) == strings.TrimSpace(job) {
		return ""
	}
	return candidate
}

// Cover downloads a plate image. No token is sent: S3 rejects a presigned URL
// that also carries an Authorization header.
func (c *Client) Cover(ctx context.Context, target string) ([]byte, string, error) {
	res, err := c.send(ctx, http.MethodGet, target, nil, "", imageLimit)
	if err != nil {
		return nil, "", err
	}
	kind := imageType(res.body)
	if !res.ok() || kind == "" {
		return nil, "", ErrUnexpected
	}
	return res.body, kind, nil
}

// imageType sniffs the format; S3 labels every image binary/octet-stream.
func imageType(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(b, []byte("\xff\xd8\xff")):
		return "image/jpeg"
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "image/webp"
	}
	return ""
}
