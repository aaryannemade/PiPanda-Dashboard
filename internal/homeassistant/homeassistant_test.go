package homeassistant

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"git.hellish.dev/adg/pipanda-dashboard/internal/fetch"
)

func TestNormalizeURL(t *testing.T) {
	for raw, want := range map[string]string{
		"http://homeassistant.local:8123":        "http://homeassistant.local:8123",
		"  http://homeassistant.local:8123/  ":   "http://homeassistant.local:8123",
		"https://ha.example.com/lovelace/0":      "https://ha.example.com",
		"http://user:pw@192.168.1.20:8123/api/?": "http://192.168.1.20:8123",
		"":                                       "",
		"homeassistant.local:8123":               "",
		"ftp://ha.example.com":                   "",
		"http://":                                "",
	} {
		got, err := NormalizeURL(raw)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("NormalizeURL(%q) = %q, %v", raw, got, err)
		}
	}
}

func serve(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return New(server.URL, "secret")
}

func TestProbe(t *testing.T) {
	for want, c := range map[error]struct {
		status int
		body   string
	}{
		nil:             {200, `{"message":"API running."}`},
		ErrUnauthorized: {401, ``},
		ErrUnexpected:   {200, `<html>router login</html>`},
	} {
		client := serve(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer secret" || r.URL.Path != "/api/" {
				t.Error("wrong request")
			}
			w.WriteHeader(c.status)
			_, _ = io.WriteString(w, c.body)
		})
		if err := client.Probe(context.Background()); !errors.Is(err, want) {
			t.Errorf("got %v, want %v", err, want)
		}
	}
	if err := New("http://127.0.0.1:1", "x").Probe(context.Background()); !errors.Is(err, ErrUnreachable) {
		t.Errorf("closed port: %v", err)
	}
}

func TestStates(t *testing.T) {
	client := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `[
			{"entity_id":"light.other","state":"on","attributes":{}},
			{"entity_id":"light.desk","state":"on","attributes":{"friendly_name":"Desk","brightness":128}},
			{"entity_id":"fan.office","state":"on","attributes":{"percentage":67,"supported_features":1}},
			{"entity_id":"sensor.room","state":"21.75","attributes":{"unit_of_measurement":"°C"}},
			{"entity_id":"sensor.gone","state":"unavailable","attributes":null}]`)
	})
	states, err := client.States(context.Background(), Entities{
		Light: []string{"light.desk", "light.typo"}, Temperature: []string{"sensor.room", "sensor.gone"}, Fan: []string{"fan.office"},
	})
	if err != nil || len(states) != 5 {
		t.Fatalf("got %d states, %v", len(states), err)
	}
	desk, typo, room, gone, fan := states[0], states[1], states[2], states[3], states[4]
	if desk.Name != "Desk" || !*desk.On || *desk.BrightnessPercent != 50 || !desk.SupportsBrightness {
		t.Errorf("desk %+v", desk)
	}
	if typo.Available || typo.State != "not found" {
		t.Errorf("typo %+v", typo)
	}
	if *room.Value != 21.75 || *room.Unit != "°C" || room.On != nil {
		t.Errorf("room %+v", room)
	}
	if gone.Available || gone.Value != nil {
		t.Errorf("gone %+v", gone)
	}
	if *fan.Percentage != 67 || !fan.SupportsPercentage {
		t.Errorf("fan %+v", fan)
	}
}

func ptr[T any](v T) *T { return &v }

func TestCommandApplied(t *testing.T) {
	light := func(state string, brightness any) rawState {
		return rawState{State: fetch.Text(state), Attributes: attributes{"brightness": brightness}}
	}
	fan := rawState{State: "on", Attributes: attributes{"percentage": 66.0, "percentage_step": 33.3}}
	for name, c := range map[string]struct {
		command Command
		state   rawState
		want    bool
	}{
		"still off":       {Command{Light, "light.a", ptr(true), nil}, light("off", nil), false},
		"on":              {Command{Light, "light.a", ptr(true), nil}, light("on", 3.0), true},
		"still on":        {Command{Light, "light.a", ptr(false), nil}, light("on", 3.0), false},
		"off":             {Command{Light, "light.a", ptr(false), nil}, light("off", nil), true},
		"still dimming":   {Command{Light, "light.a", ptr(true), ptr(40)}, light("on", 255.0), false},
		"dimmed":          {Command{Light, "light.a", ptr(true), ptr(40)}, light("on", 102.0), true},
		"nearest speed":   {Command{Fan, "fan.a", ptr(true), ptr(50)}, fan, true},
		"different speed": {Command{Fan, "fan.a", ptr(true), ptr(10)}, fan, false},
	} {
		if got := c.command.appliedTo(c.state); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestCommands(t *testing.T) {
	entities := Entities{Light: []string{"light.a", "switch.b"}, Temperature: []string{"sensor.c"}, Fan: []string{"fan.d"}}
	for name, c := range map[string]struct {
		command Command
		want    error
	}{
		"other entity": {Command{Light, "light.z", ptr(true), nil}, ErrInvalidEntity},
		"other group":  {Command{Fan, "light.a", ptr(true), nil}, ErrInvalidEntity},
		"reading":      {Command{Temperature, "sensor.c", ptr(true), nil}, ErrReadOnly},
		"nothing":      {Command{Light, "light.a", nil, nil}, ErrMissingAction},
		"too much":     {Command{Light, "light.a", nil, ptr(101)}, ErrInvalidSpeed},
		"ok":           {Command{Light, "light.a", ptr(true), ptr(50)}, nil},
	} {
		if err := c.command.Validate(entities); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}

	var path string
	var body map[string]any
	client := serve(t, func(w http.ResponseWriter, r *http.Request) {
		path, body = r.URL.Path, nil
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = io.WriteString(w, "[]")
	})
	for _, c := range []struct {
		command Command
		path    string
		key     string
		value   any
	}{
		{Command{Light, "light.a", ptr(true), ptr(50)}, "/api/services/light/turn_on", "brightness_pct", 50.0},
		{Command{Light, "switch.b", ptr(true), nil}, "/api/services/switch/turn_on", "entity_id", "switch.b"},
		{Command{Fan, "fan.d", ptr(false), ptr(50)}, "/api/services/fan/turn_off", "percentage", nil},
		{Command{Fan, "fan.d", ptr(true), ptr(30)}, "/api/services/fan/set_percentage", "percentage", 30.0},
	} {
		if err := client.Control(context.Background(), c.command); err != nil {
			t.Fatal(err)
		}
		if path != c.path || body[c.key] != c.value {
			t.Errorf("%+v called %s with %v", c.command, path, body)
		}
	}
	if err := client.Control(context.Background(), Command{Light, "switch.b", nil, ptr(5)}); !errors.Is(err, ErrBrightness) {
		t.Errorf("switch brightness: %v", err)
	}
}
