// Package homeassistant reads and controls a fixed set of Home Assistant
// entities. The access token gives full control of the user's home, so it is
// never logged and never put in an error.
package homeassistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.hellish.dev/adg/pipanda-dashboard/internal/fetch"
)

var (
	ErrUnauthorized = errors.New("home assistant rejected the access token")
	ErrUnreachable  = errors.New("home assistant is unreachable")
	ErrUnexpected   = errors.New("unexpected home assistant response")

	ErrInvalidURL    = errors.New("invalid address")
	ErrInvalidEntity = errors.New("invalid entity id")
	ErrBrightness    = errors.New("entity does not support brightness")
	ErrPercentage    = errors.New("entity does not support percentage")
	ErrReadOnly      = errors.New("temperature entities are read-only")
	ErrMissingAction = errors.New("no action given")
	ErrInvalidSpeed  = errors.New("percentage out of range")
)

type Group string

const (
	Light       Group = "light"
	Temperature Group = "temperature"
	Fan         Group = "fan"
)

// Entities are the configured ids per role. The grouping is the user's own: a
// lamp may well be a `switch.*`.
type Entities struct {
	Light       []string `json:"light"`
	Temperature []string `json:"temperature"`
	Fan         []string `json:"fan"`
}

// Each calls fn for every entity, in display order.
func (e Entities) Each(fn func(Group, int, string)) {
	for _, group := range []struct {
		name Group
		ids  []string
	}{{Light, e.Light}, {Temperature, e.Temperature}, {Fan, e.Fan}} {
		for i, id := range group.ids {
			fn(group.name, i, id)
		}
	}
}

// Add appends an entity to its group.
func (e *Entities) Add(group Group, id string) {
	switch group {
	case Light:
		e.Light = append(e.Light, id)
	case Temperature:
		e.Temperature = append(e.Temperature, id)
	case Fan:
		e.Fan = append(e.Fan, id)
	}
}

func (e Entities) contains(group Group, id string) bool {
	switch group {
	case Light:
		return slices.Contains(e.Light, id)
	case Fan:
		return slices.Contains(e.Fan, id)
	case Temperature:
		return slices.Contains(e.Temperature, id)
	}
	return false
}

// NormalizeURL reduces a typed or pasted address to scheme, host and port.
func NormalizeURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return "", ErrInvalidURL
	}
	return u.Scheme + "://" + u.Host, nil
}

type Client struct {
	BaseURL, Token string
	HTTP           *http.Client
}

func New(baseURL, token string) *Client {
	return &Client{baseURL, token, &http.Client{
		Timeout: 15 * time.Second,
		// A redirect would carry the request somewhere the user did not enter.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (c *Client) send(ctx context.Context, method, path string, payload any, limit int64) (int, []byte, error) {
	var body bytes.Buffer
	if payload != nil {
		if err := json.NewEncoder(&body).Encode(payload); err != nil {
			return 0, nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, &body)
	if err != nil {
		return 0, nil, ErrUnreachable
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return 0, nil, ErrUnreachable
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return 0, nil, ErrUnauthorized
	}
	data, err := fetch.ReadAll(res.Body, limit)
	if err != nil {
		return 0, nil, ErrUnexpected
	}
	return res.StatusCode, data, nil
}

// Probe confirms that the address is a Home Assistant that accepts the token.
func (c *Client) Probe(ctx context.Context) error {
	status, body, err := c.send(ctx, http.MethodGet, "/api/", nil, 8<<10)
	if err != nil {
		return err
	}
	if status != http.StatusOK || !bytes.Contains(body, []byte("API running")) {
		return ErrUnexpected
	}
	return nil
}

// State is the part of an entity the dashboard shows. Raw attributes are left
// out: they differ per integration and can hold unrelated device data.
type State struct {
	EntityID           string   `json:"entity_id"`
	Group              Group    `json:"group"`
	Name               string   `json:"name"`
	State              string   `json:"state"`
	Available          bool     `json:"available"`
	Unit               *string  `json:"unit"`
	Value              *float64 `json:"value"`
	On                 *bool    `json:"on"`
	BrightnessPercent  *int     `json:"brightness_percent"`
	SupportsBrightness bool     `json:"supports_brightness"`
	Percentage         *int     `json:"percentage"`
	SupportsPercentage bool     `json:"supports_percentage"`
}

type rawState struct {
	ID         fetch.Text `json:"entity_id"`
	State      fetch.Text `json:"state"`
	Attributes attributes `json:"attributes"`
}

type attributes map[string]any

func (a *attributes) UnmarshalJSON(data []byte) error {
	var m map[string]any
	if json.Unmarshal(data, &m) != nil {
		m = nil
	}
	*a = m
	return nil
}

func (a attributes) text(name string) *string {
	if s, ok := a[name].(string); ok {
		return &s
	}
	return nil
}

func (a attributes) number(name string) *float64 {
	switch v := a[name].(type) {
	case float64:
		return &v
	case string:
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return &f
		}
	}
	return nil
}

// States reads the configured entities, in configured order. Ids that Home
// Assistant does not know are included, so that a typo is visible.
func (c *Client) States(ctx context.Context, entities Entities) ([]State, error) {
	status, body, err := c.send(ctx, http.MethodGet, "/api/states", nil, 8<<20)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, ErrUnexpected
	}
	wanted := map[string]*rawState{}
	entities.Each(func(_ Group, _ int, id string) { wanted[id] = nil })

	// Decoded one at a time: a large installation has thousands of entities.
	dec := json.NewDecoder(bytes.NewReader(body))
	if token, err := dec.Token(); err != nil || token != json.Delim('[') {
		return nil, ErrUnexpected
	}
	for dec.More() {
		var entity rawState
		if err := dec.Decode(&entity); err != nil {
			return nil, ErrUnexpected
		}
		if _, ok := wanted[string(entity.ID)]; ok {
			wanted[string(entity.ID)] = &entity
		}
	}

	out := []State{}
	entities.Each(func(group Group, _ int, id string) { out = append(out, project(id, group, wanted[id])) })
	return out, nil
}

func project(id string, group Group, raw *rawState) State {
	s := State{EntityID: id, Group: group, Name: id, State: "not found"}
	if group != Temperature {
		s.On = new(bool)
	}
	if raw == nil {
		return s
	}
	s.State = string(raw.State)
	if s.State == "" {
		s.State = "unknown"
	}
	s.Available = s.State != "unavailable" && s.State != "unknown"
	if name := raw.Attributes.text("friendly_name"); name != nil {
		s.Name = *name
	}
	s.Unit = raw.Attributes.text("unit_of_measurement")
	switch group {
	case Temperature:
		if f, err := strconv.ParseFloat(s.State, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			s.Value = &f
		}
	case Light:
		*s.On = s.State == "on"
		if v := raw.Attributes.number("brightness"); v != nil {
			s.BrightnessPercent = percent(*v * 100 / 255)
		}
		s.SupportsBrightness = supportsBrightness(raw.Attributes)
	case Fan:
		*s.On = s.State == "on"
		if v := raw.Attributes.number("percentage"); v != nil {
			s.Percentage = percent(*v)
		}
		// FanEntityFeature.SET_SPEED is bit 0.
		if v := raw.Attributes.number("supported_features"); v != nil {
			s.SupportsPercentage = int64(*v)&1 != 0
		}
	}
	return s
}

func percent(v float64) *int {
	p := int(math.Round(min(max(v, 0), 100)))
	return &p
}

func supportsBrightness(a attributes) bool {
	if a["brightness"] != nil {
		return true
	}
	modes, _ := a["supported_color_modes"].([]any)
	return slices.ContainsFunc(modes, func(mode any) bool { s, ok := mode.(string); return ok && s != "onoff" })
}

type Command struct {
	Group      Group  `json:"group"`
	EntityID   string `json:"entity_id"`
	On         *bool  `json:"on"`
	Percentage *int   `json:"percentage"`
}

// Validate checks a command against the configured entities. Only configured
// ids, in their own group, may ever be controlled.
func (cmd Command) Validate(entities Entities) error {
	switch {
	case cmd.Group == Temperature:
		return ErrReadOnly
	case !entities.contains(cmd.Group, cmd.EntityID):
		return ErrInvalidEntity
	case cmd.On == nil && cmd.Percentage == nil:
		return ErrMissingAction
	case cmd.Percentage != nil && (*cmd.Percentage < 0 || *cmd.Percentage > 100):
		return ErrInvalidSpeed
	}
	return nil
}

const awaitInterval = 200 * time.Millisecond

// Await returns once the entity reports what the command asked for, or when ctx
// ends. Home Assistant accepts a command before the device has carried it out,
// so a state read right after Control is often still the old one.
func (c *Client) Await(ctx context.Context, cmd Command) {
	for {
		status, body, err := c.send(ctx, http.MethodGet, "/api/states/"+url.PathEscape(cmd.EntityID), nil, 256<<10)
		var raw rawState
		if err != nil || status != http.StatusOK || json.Unmarshal(body, &raw) != nil || cmd.appliedTo(raw) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(awaitInterval):
		}
	}
}

func (cmd Command) appliedTo(raw rawState) bool {
	on := raw.State == "on"
	if cmd.On != nil && !*cmd.On {
		return !on
	}
	if cmd.Percentage == nil {
		return on
	}
	if *cmd.Percentage == 0 {
		return !on
	}
	state, tolerance := project(cmd.EntityID, cmd.Group, &raw), 2.0
	level := state.BrightnessPercent
	if cmd.Group == Fan {
		level = state.Percentage
		// A fan with three speeds turns 50% into 66%.
		if step := raw.Attributes.number("percentage_step"); step != nil {
			tolerance += *step
		}
	}
	return on && level != nil && math.Abs(float64(*level-*cmd.Percentage)) <= tolerance
}

// Control runs a validated command.
func (c *Client) Control(ctx context.Context, cmd Command) error {
	domain, _, _ := strings.Cut(cmd.EntityID, ".")
	service, payload := "turn_on", map[string]any{"entity_id": cmd.EntityID}
	switch {
	case cmd.On != nil && !*cmd.On:
		service = "turn_off"
	case cmd.Percentage == nil:
	case cmd.Group == Light:
		if domain != "light" {
			return ErrBrightness
		}
		payload["brightness_pct"] = *cmd.Percentage
	case cmd.Group == Fan:
		if domain != "fan" {
			return ErrPercentage
		}
		service = "set_percentage"
		payload["percentage"] = *cmd.Percentage
	}
	status, _, err := c.send(ctx, http.MethodPost, "/api/services/"+domain+"/"+service, payload, 1<<20)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return ErrUnexpected
	}
	return nil
}
