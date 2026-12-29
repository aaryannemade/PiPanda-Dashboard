package fake

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"
)

const (
	HomeAssistantToken = "ha-token"
	HomeAssistantDelay = 700 * time.Millisecond
)

// HomeAssistant simulates an instance with one light, one fan and one sensor.
type HomeAssistant struct {
	*httptest.Server
	mu    sync.Mutex
	state map[string]map[string]any
}

func NewHomeAssistant() *HomeAssistant {
	h := &HomeAssistant{state: map[string]map[string]any{
		"light.desk":  {"state": "off", "attributes": map[string]any{"friendly_name": "Desk lamp", "supported_color_modes": []string{"brightness"}}},
		"fan.room":    {"state": "off", "attributes": map[string]any{"friendly_name": "Room fan", "supported_features": 1}},
		"sensor.room": {"state": "21.5", "attributes": map[string]any{"friendly_name": "Room", "unit_of_measurement": "°C"}},
		"lock.front":  {"state": "locked", "attributes": map[string]any{"friendly_name": "Front door"}},
	}}
	h.Server = httptest.NewServer(http.HandlerFunc(h.serve))
	return h
}

func (h *HomeAssistant) State(id string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.state[id]["state"].(string)
}

func (h *HomeAssistant) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+HomeAssistantToken {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/api/")
	if service, ok := strings.CutPrefix(path, "services/"); ok {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		id, _ := body["entity_id"].(string)
		entity := h.state[id]
		if entity == nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		// Like most real devices, this one reports back after the reply.
		time.AfterFunc(HomeAssistantDelay, func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			entity["state"] = "on"
			if strings.HasSuffix(service, "turn_off") {
				entity["state"] = "off"
			}
			attributes := entity["attributes"].(map[string]any)
			if v, ok := body["brightness_pct"].(float64); ok {
				attributes["brightness"] = v * 255 / 100
			}
			if v, ok := body["percentage"]; ok {
				attributes["percentage"] = v
			}
		})
		_, _ = w.Write([]byte("[]"))
		return
	}
	if id, ok := strings.CutPrefix(path, "states/"); ok {
		if h.state[id] == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"entity_id": id, "state": h.state[id]["state"], "attributes": h.state[id]["attributes"]})
		return
	}
	if path == "states" {
		list := []map[string]any{}
		for id, entity := range h.state {
			list = append(list, map[string]any{"entity_id": id, "state": entity["state"], "attributes": entity["attributes"]})
		}
		_ = json.NewEncoder(w).Encode(list)
		return
	}
	_, _ = w.Write([]byte(`{"message":"API running."}`))
}
