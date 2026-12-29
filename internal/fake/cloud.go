package fake

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"image"
	"image/color"
	"image/png"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	"git.hellish.dev/adg/pipanda-dashboard/internal/bambu/cloud"
	"git.hellish.dev/adg/pipanda-dashboard/internal/bambu/signing"
)

const (
	// Password and Code are what the simulated cloud accepts. An account that
	// starts with "code" or "tfa" needs a second step.
	Password = "bambu-password"
	Code     = "123456"
	Token    = "fake-token"
	Username = "u_4242"
)

// Device is one printer bound to every account.
type Device struct{ Serial, Name, Model, AccessCode string }

// Cloud simulates the Bambu HTTP API.
type Cloud struct {
	*httptest.Server
	// Key is the key behind the issued signing certificate.
	Key *rsa.PrivateKey

	mqtt string

	mu      sync.Mutex
	devices []Device
	taskID  int64
	model   string
	calls   map[string]int
}

func NewCloud(broker *Broker, devices ...Device) (*Cloud, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	c := &Cloud{Key: key, mqtt: "tcp://" + broker.Address, devices: devices, taskID: 1, model: "Snail", calls: map[string]int{}}
	c.Server = httptest.NewServer(http.HandlerFunc(c.serve))
	return c, nil
}

// Endpoints points the app at this server.
func (c *Cloud) Endpoints(cloud.Region) cloud.Endpoints {
	return cloud.Endpoints{API: c.URL, Web: c.URL, SMS: c.URL, MQTT: c.mqtt}
}

// SetTask replaces the newest entry in the print history.
func (c *Cloud) SetTask(id int64, model string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.taskID, c.model = id, model
}

func (c *Cloud) Calls(path string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls[path]
}

func (c *Cloud) serve(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	c.calls[r.URL.Path]++
	devices, taskID, model := c.devices, c.taskID, c.model
	c.mu.Unlock()
	reply := func(status int, v any) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	var body map[string]string
	_ = json.NewDecoder(r.Body).Decode(&body)

	switch r.URL.Path {
	case "/v1/user-service/user/login":
		switch {
		case body["code"] == Code, body["password"] == Password && !strings.HasPrefix(body["account"], "code") && !strings.HasPrefix(body["account"], "tfa"):
			reply(200, map[string]any{"accessToken": Token})
		case body["code"] != "":
			reply(400, map[string]any{"code": 2})
		case body["password"] != Password:
			reply(400, map[string]any{"error": "wrong password"})
		case strings.HasPrefix(body["account"], "tfa"):
			reply(200, map[string]any{"loginType": "tfa", "tfaKey": "key"})
		default:
			reply(200, map[string]any{"loginType": "verifyCode"})
		}
		return
	case "/v1/user-service/user/sendemail/code":
		reply(200, map[string]any{})
		return
	case "/api/sign-in/tfa":
		if body["tfaKey"] != "key" || body["tfaCode"] != Code {
			reply(400, map[string]any{})
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "token", Value: Token})
		return
	case "/cover.png":
		plate := image.NewRGBA(image.Rect(0, 0, 64, 64))
		for i := range 64 * 64 {
			plate.Set(i%64, i/64, color.RGBA{uint8(i % 64 * 4), 174, uint8(i / 64 * 4), 255})
		}
		_ = png.Encode(w, plate)
		return
	}

	if r.Header.Get("Authorization") != "Bearer "+Token {
		reply(401, map[string]any{})
		return
	}
	switch {
	case r.URL.Path == "/v1/design-user-service/my/preference":
		reply(200, map[string]any{"uid": 4242})
	case r.URL.Path == "/v1/iot-service/api/user/bind":
		list := []map[string]any{}
		for _, d := range devices {
			list = append(list, map[string]any{
				"dev_id": d.Serial, "name": d.Name, "dev_product_name": d.Model, "dev_access_code": d.AccessCode + "\n", "online": true,
			})
		}
		reply(200, map[string]any{"devices": list})
	case r.URL.Path == "/v1/user-service/my/tasks":
		reply(200, map[string]any{"hits": []any{map[string]any{
			"id": taskID, "title": "plate", "designTitle": model, "cover": c.URL + "/cover.png",
		}}})
	case strings.HasPrefix(r.URL.Path, "/v1/iot-service/api/user/applications/"):
		certificate, err := c.certificate()
		if err != nil {
			reply(500, map[string]any{})
			return
		}
		reply(200, map[string]any{
			"code": 0, "cert": certificate, "key": signing.WrapKey(c.Key),
			"crl": []string{"-----BEGIN X509 CRL-----\nfake\n-----END X509 CRL-----\n"},
		})
	default:
		reply(404, map[string]any{})
	}
}

func (c *Cloud) certificate() (string, error) {
	issuer := &x509.Certificate{Subject: pkix.Name{CommonName: "fake.bambulab.com"}}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "app"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(1, 0, 0),
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, issuer, &c.Key.PublicKey, c.Key)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), err
}
