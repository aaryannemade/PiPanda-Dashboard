// Command simulator runs PiPanda against simulated printers, a simulated Bambu
// cloud, Home Assistant and camera. Nothing leaves this machine.
package main

import (
	"fmt"
	"log"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"time"

	"git.hellish.dev/adg/pipanda-dashboard/internal/app"
	"git.hellish.dev/adg/pipanda-dashboard/internal/fake"
)

const (
	email    = "admin@example.com"
	password = "password123"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	address := "127.0.0.1:8080"
	if len(os.Args) > 1 {
		address = os.Args[1]
	}
	broker, err := fake.NewBroker("127.0.0.1:0", false)
	if err != nil {
		return err
	}
	defer broker.Close()
	devices := []fake.Device{
		{Serial: "SIM0001", Name: "Workshop", Model: "P1S", AccessCode: "11111111"},
		{Serial: "SIM0002", Name: "Office", Model: "P1P", AccessCode: "22222222"},
	}
	cloud, err := fake.NewCloud(broker, devices...)
	if err != nil {
		return err
	}
	defer cloud.Close()
	for i, d := range devices {
		p, err := broker.Add(d.Serial, fake.Username, fake.Token)
		if err != nil {
			return err
		}
		p.Key = &cloud.Key.PublicKey
		if i == 0 {
			go printForever(p)
		}
	}
	ha := fake.NewHomeAssistant()
	defer ha.Close()
	oidc := fake.NewOIDC(map[string]any{"sub": "sso", "email": "sso@example.com", "email_verified": true, "name": "SSO", "groups": []string{"pipanda-admins"}})
	defer oidc.Close()
	camera := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprint(w, `<body style="background:#234;color:#fff">Simulated camera</body>`)
	}))
	defer camera.Close()
	cameraURL, err := url.Parse(camera.URL)
	if err != nil {
		return err
	}

	state, err := os.MkdirTemp("", "pipanda-simulator-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(state)
	a := app.New(app.Config{StateDir: state, Camera: cameraURL, Endpoints: cloud.Endpoints})
	if err := a.Bootstrap(); err != nil {
		return err
	}
	if err := a.Setup(email, password); err != nil {
		return err
	}
	fmt.Printf("Dashboard:      http://%s  (%s / %s)\n", address, email, password)
	fmt.Printf("Bambu Lab:      any email / %s, code %s\n", fake.Password, fake.Code)
	fmt.Printf("Home Assistant: %s / %s\n", ha.URL, fake.HomeAssistantToken)
	fmt.Printf("OpenID Connect: %s / %s / %s\n", oidc.URL, fake.OIDCClient, fake.OIDCSecret)
	return a.Serve(address)
}

// printForever keeps a job progressing while its state is RUNNING, so that the
// pause and stop buttons have a visible effect.
func printForever(p *fake.Printer) {
	p.Report(map[string]any{
		"gcode_state": "RUNNING", "subtask_name": "Benchy", "mc_percent": 0, "layer_num": 0, "total_layer_num": 200,
		"mc_remaining_time": 100, "nozzle_target_temper": 220, "bed_target_temper": 60,
	})
	percent := 0
	for range time.Tick(time.Second) {
		fields := map[string]any{"nozzle_temper": 219 + 2*rand.Float64(), "bed_temper": 59.5 + rand.Float64()}
		if p.State("gcode_state") == "RUNNING" {
			percent = (percent + 1) % 100
			fields["mc_percent"], fields["layer_num"], fields["mc_remaining_time"] = percent, percent*2, 100-percent
		}
		p.Report(fields)
	}
}
