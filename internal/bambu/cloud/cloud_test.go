package cloud

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type call struct {
	path, auth string
	body       map[string]string
}

// serve answers "METHOD /path" keys and records the calls.
func serve(t *testing.T, routes map[string]http.HandlerFunc) (*Client, *[]call) {
	t.Helper()
	calls := &[]call{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.UserAgent(), "bambu_network_agent/") || r.Header.Get("X-BBL-Client-Name") != "OrcaSlicer" {
			t.Errorf("%s lacks the Orca Slicer headers", r.URL.Path)
		}
		c := call{path: r.URL.Path, auth: r.Header.Get("Authorization")}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &c.body)
		*calls = append(*calls, c)
		if h := routes[r.Method+" "+r.URL.Path]; h != nil {
			h(w, r)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	return New(Endpoints{API: server.URL, Web: server.URL, SMS: server.URL + "/sms"}), calls
}

func respond(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

const loginPath = "POST /v1/user-service/user/login"

func TestLogin(t *testing.T) {
	for name, c := range map[string]struct {
		status int
		body   string
		want   Outcome
		err    error
	}{
		"token":       {200, `{"accessToken":"abc"}`, Outcome{Token: "abc"}, nil},
		"code":        {200, `{"accessToken":"","loginType":"verifyCode"}`, Outcome{CodeRequired: true}, nil},
		"tfa":         {200, `{"loginType":"tfa","tfaKey":"k"}`, Outcome{TFAKey: "k"}, nil},
		"unknown":     {200, `{"loginType":"new"}`, Outcome{}, ErrUnexpected},
		"not json":    {200, `<html>`, Outcome{}, ErrUnexpected},
		"wrong":       {400, `{}`, Outcome{}, ErrInvalidCredentials},
		"cloudflare":  {403, `<title>Attention Required! | Cloudflare</title>`, Outcome{}, ErrCloudflare},
		"server down": {500, ``, Outcome{}, ErrUnreachable},
	} {
		t.Run(name, func(t *testing.T) {
			client, calls := serve(t, map[string]http.HandlerFunc{loginPath: respond(c.status, c.body)})
			got, err := client.Login(context.Background(), "a@b.c", "pw")
			if got != c.want || !errors.Is(err, c.err) {
				t.Fatalf("got %+v, %v", got, err)
			}
			// A verifyCode answer has already sent the code.
			if len(*calls) != 1 {
				t.Fatalf("%d requests, want 1", len(*calls))
			}
		})
	}
}

func TestLoginWithCode(t *testing.T) {
	const emailPath = "POST /v1/user-service/user/sendemail/code"
	for name, c := range map[string]struct {
		status int
		body   string
		token  string
		err    error
		calls  int
	}{
		"ok":        {200, `{"accessToken":"abc"}`, "abc", nil, 1},
		"expired":   {400, `{"code":1}`, "", ErrCodeExpired, 2},
		"incorrect": {400, `{"code":2}`, "", ErrCodeIncorrect, 1},
	} {
		t.Run(name, func(t *testing.T) {
			client, calls := serve(t, map[string]http.HandlerFunc{loginPath: respond(c.status, c.body), emailPath: respond(200, "{}")})
			token, err := client.LoginWithCode(context.Background(), "a@b.c", "123456")
			if token != c.token || !errors.Is(err, c.err) || len(*calls) != c.calls {
				t.Fatalf("got %q, %v after %d calls", token, err, len(*calls))
			}
		})
	}
}

func TestRequestCodePicksChannel(t *testing.T) {
	client, calls := serve(t, map[string]http.HandlerFunc{
		"POST /v1/user-service/user/sendemail/code":  respond(200, "{}"),
		"POST /sms/v1/user-service/user/sendsmscode": respond(200, "{}"),
	})
	for _, account := range []string{"a@b.c", "13800000000"} {
		if err := client.RequestCode(context.Background(), account); err != nil {
			t.Fatal(err)
		}
	}
	if (*calls)[0].body["email"] != "a@b.c" || (*calls)[1].body["phone"] != "13800000000" {
		t.Fatalf("calls %+v", *calls)
	}
}

func TestLoginWithTFAReadsCookie(t *testing.T) {
	client, _ := serve(t, map[string]http.HandlerFunc{"POST /api/sign-in/tfa": func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "token", Value: "abc", HttpOnly: true})
	}})
	if token, err := client.LoginWithTFA(context.Background(), "k", "1"); err != nil || token != "abc" {
		t.Fatalf("got %q, %v", token, err)
	}
}

func jwt(claims string) string {
	return "h." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".s"
}

func TestMQTTUsername(t *testing.T) {
	client, calls := serve(t, map[string]http.HandlerFunc{"GET /v1/design-user-service/my/preference": respond(200, `{"uid":1234567}`)})
	if name, err := client.MQTTUsername(context.Background(), jwt(`{"username":"u_1"}`)); err != nil || name != "u_1" || len(*calls) != 0 {
		t.Fatalf("got %q, %v", name, err)
	}
	if name, err := client.MQTTUsername(context.Background(), "opaque"); err != nil || name != "u_1234567" {
		t.Fatalf("got %q, %v", name, err)
	}
	if (*calls)[0].auth != "Bearer opaque" {
		t.Fatal("token was not sent")
	}
}

func TestTokenExpiry(t *testing.T) {
	now := time.Unix(1000, 0)
	if got := TokenExpiry(jwt(`{"exp":5000}`), now); !got.Equal(time.Unix(5000, 0)) {
		t.Fatal(got)
	}
	if got := TokenExpiry("opaque", now); !got.Equal(now.AddDate(0, 0, 90)) {
		t.Fatal(got)
	}
}

func TestDevices(t *testing.T) {
	path := "GET /v1/iot-service/api/user/bind"
	client, _ := serve(t, map[string]http.HandlerFunc{path: respond(200,
		`{"devices":[{"dev_id":"S1","name":"Panda","online":true,"dev_product_name":"P1S","dev_access_code":"1234\n"},{"name":"no id"}]}`)})
	devices, err := client.Devices(context.Background(), "t")
	if err != nil || len(devices) != 1 || devices[0] != (Device{"S1", "Panda", "P1S", true, "1234"}) {
		t.Fatalf("got %+v, %v", devices, err)
	}
	client, _ = serve(t, map[string]http.HandlerFunc{path: respond(200, `{"devices":null}`)})
	if devices, err := client.Devices(context.Background(), "t"); err != nil || len(devices) != 0 {
		t.Fatalf("null list: %v, %v", devices, err)
	}
	client, _ = serve(t, map[string]http.HandlerFunc{path: respond(200, `{}`)})
	if _, err := client.Devices(context.Background(), "t"); !errors.Is(err, ErrUnexpected) {
		t.Fatalf("missing list: %v", err)
	}
}

func TestLatestTaskAndCover(t *testing.T) {
	const png = "\x89PNG\r\n\x1a\nrest"
	client, calls := serve(t, map[string]http.HandlerFunc{
		"GET /v1/user-service/my/tasks": respond(200, `{"hits":[{"id":7,"title":"job","designTitle":"Snail","cover":"https://x/y.png"}]}`),
		"GET /cover.png":                respond(200, png),
		"GET /cover.html":               respond(200, "<!DOCTYPE html>"),
	})
	task, err := client.LatestTask(context.Background(), "t", "S1")
	if err != nil || *task != (Task{7, "job", "Snail", "https://x/y.png"}) {
		t.Fatalf("got %+v, %v", task, err)
	}
	image, kind, err := client.Cover(context.Background(), client.Endpoints.API+"/cover.png")
	if err != nil || string(image) != png || kind != "image/png" {
		t.Fatalf("got %q, %v", kind, err)
	}
	// S3 rejects a presigned URL that also carries credentials.
	if last := (*calls)[len(*calls)-1]; last.auth != "" {
		t.Fatal("the token was sent to the image host")
	}
	if _, _, err := client.Cover(context.Background(), client.Endpoints.API+"/cover.html"); err == nil {
		t.Fatal("an HTML page was accepted as an image")
	}
}

func TestProfile(t *testing.T) {
	const job = "1plate 4color AMS "
	for want, task := range map[string]Task{
		"Snail":  {Title: job, DesignTitle: "Snail"},
		"":       {Title: "1plate 4color AMS"},
		"Benchy": {Title: "Benchy"},
	} {
		if got := task.Profile(job); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
