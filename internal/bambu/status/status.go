// Package status accumulates printer reports.
//
// The P1 series sends only the fields that changed, so the full document has to
// be built up here. It stays a JSON tree instead of structs: Bambu's schema has
// ~150 undocumented fields and structs would drop whatever firmware adds next.
package status

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"strconv"
)

type Object = map[string]any

// Decode parses one report, keeping numbers exactly as sent.
func Decode(payload []byte) (Object, error) {
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.UseNumber()
	var root Object
	if err := dec.Decode(&root); err != nil {
		return nil, err
	}
	if root == nil {
		return nil, errors.New("report is not an object")
	}
	return root, nil
}

// Document is the accumulated `print` object. It is not safe for concurrent use.
type Document struct{ fields Object }

func New() *Document { return &Document{fields: Object{}} }

func (d *Document) Empty() bool { return len(d.fields) == 0 }

// Apply merges a decoded report and says whether it carried printer status.
// The report must not be used afterwards.
func (d *Document) Apply(root Object) bool {
	print, ok := root["print"].(Object)
	if !ok {
		return false
	}
	merge(d.fields, print)
	return true
}

// merge combines objects key by key and replaces everything else whole: the
// printer resends a complete array when any element of it changes.
func merge(dst, src Object) {
	for key, value := range src {
		if from, ok := value.(Object); ok {
			if into, ok := dst[key].(Object); ok {
				merge(into, from)
				continue
			}
		}
		dst[key] = value
	}
}

func (d *Document) JSON() ([]byte, error) { return json.Marshal(d.fields) }

func (d *Document) text(name string) *string {
	if s, ok := d.fields[name].(string); ok {
		return &s
	}
	return nil
}

// integer also accepts quoted numbers; Bambu is inconsistent about them.
func (d *Document) integer(name string) *int64 {
	switch v := d.fields[name].(type) {
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return &i
		}
		if f, err := v.Float64(); err == nil && math.Abs(f) < math.MaxInt64 {
			i := int64(f)
			return &i
		}
	case string:
		if i, err := strconv.ParseInt(v, 10, 64); err == nil {
			return &i
		}
	}
	return nil
}

func (d *Document) number(name string) *float64 {
	var raw string
	switch v := d.fields[name].(type) {
	case json.Number:
		raw = v.String()
	case string:
		raw = v
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}
	return &f
}

// JobName is the current job, or empty when none was ever reported.
func (d *Document) JobName() string {
	if name := d.text("subtask_name"); name != nil {
		return *name
	}
	return ""
}

func (d *Document) lightOn(node string) *bool {
	lights, _ := d.fields["lights_report"].([]any)
	for _, item := range lights {
		light, _ := item.(Object)
		if light["node"] != node {
			continue
		}
		if mode, ok := light["mode"].(string); ok {
			on := mode != "off"
			return &on
		}
	}
	return nil
}

// fanPercent converts the reported level, a quoted 0-15, to a percentage.
func (d *Document) fanPercent(name string) *int {
	raw := d.text(name)
	if raw == nil {
		return nil
	}
	level, err := strconv.ParseUint(*raw, 10, 16)
	if err != nil {
		return nil
	}
	percent := (int(min(level, 15))*100 + 7) / 15
	return &percent
}

var speedNames = map[int64]string{1: "silent", 2: "standard", 3: "sport", 4: "ludicrous"}

// Meta is what the dashboard shows that the printer does not report itself.
type Meta struct {
	ID, Name, Model string
	Serial          string
	Connection      string
	CameraURL       string
	CameraStream    string
	Online          bool
	SignedControls  bool
	ThumbnailURL    string
	JobProfile      string
}

type Temperature struct {
	Current *float64 `json:"current"`
	Target  *float64 `json:"target"`
}

type Dashboard struct {
	APIVersion int `json:"api_version"`
	Printer    struct {
		ID           string  `json:"id"`
		Serial       string  `json:"serial"`
		Name         string  `json:"name"`
		Model        string  `json:"model"`
		Online       bool    `json:"online"`
		Connection   string  `json:"connection"`
		State        *string `json:"state"`
		WifiSignal   *string `json:"wifi_signal"`
		ErrorCode    *int64  `json:"error_code"`
		ActiveAlerts *int    `json:"active_alerts"`
	} `json:"printer"`
	Camera struct {
		Available  bool    `json:"available"`
		PlayerURL  *string `json:"player_url"`
		StreamName string  `json:"stream_name"`
	} `json:"camera"`
	Job struct {
		Name             *string `json:"name"`
		Profile          *string `json:"profile"`
		ThumbnailURL     *string `json:"thumbnail_url"`
		State            *string `json:"state"`
		Result           *string `json:"result"`
		ProgressPercent  *int64  `json:"progress_percent"`
		RemainingMinutes *int64  `json:"remaining_minutes"`
		Layer            *int64  `json:"layer"`
		TotalLayers      *int64  `json:"total_layers"`
	} `json:"job"`
	Controls struct {
		Temperatures struct {
			Nozzle  Temperature `json:"nozzle"`
			Bed     Temperature `json:"bed"`
			Chamber Temperature `json:"chamber"`
		} `json:"temperatures"`
		Fans struct {
			Cooling *int `json:"cooling_percent"`
			Aux     *int `json:"aux_percent"`
			Chamber *int `json:"chamber_percent"`
		} `json:"fans"`
		Light struct {
			On *bool `json:"on"`
		} `json:"light"`
		Print struct {
			SpeedLevel *string `json:"speed_level"`
		} `json:"print"`
		Extruder struct {
			NozzleDiameter *string `json:"nozzle_diameter"`
		} `json:"extruder"`
	} `json:"controls"`
	Filament struct {
		AMS           any `json:"ams"`
		ExternalSpool any `json:"external_spool"`
	} `json:"filament"`
	Capabilities struct {
		Light       bool `json:"light_control"`
		Print       bool `json:"print_control"`
		Temperature bool `json:"temperature_control"`
		Fan         bool `json:"fan_control"`
	} `json:"capabilities"`
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// Dashboard projects the document into the stable shape the frontend uses. The
// result shares the AMS subtrees with the document, so encode it before the
// next Apply.
func (d *Document) Dashboard(meta Meta) *Dashboard {
	out := &Dashboard{APIVersion: 2}

	out.Printer.ID, out.Printer.Serial = meta.ID, meta.Serial
	out.Printer.Name, out.Printer.Model = meta.Name, meta.Model
	out.Printer.Online, out.Printer.Connection = meta.Online, meta.Connection
	out.Printer.State = d.text("gcode_state")
	out.Printer.WifiSignal = d.text("wifi_signal")
	out.Printer.ErrorCode = d.integer("print_error")
	if alerts, ok := d.fields["hms"].([]any); ok {
		n := len(alerts)
		out.Printer.ActiveAlerts = &n
	}

	out.Camera.PlayerURL = optional(meta.CameraURL)
	out.Camera.Available = meta.CameraURL != ""
	out.Camera.StreamName = meta.CameraStream

	out.Job.Name = d.text("subtask_name")
	out.Job.Profile = optional(meta.JobProfile)
	out.Job.ThumbnailURL = optional(meta.ThumbnailURL)
	out.Job.State = out.Printer.State
	if state := out.Printer.State; state != nil {
		switch *state {
		case "FINISH":
			out.Job.Result = optional("success")
		case "FAILED":
			out.Job.Result = optional("failed")
		}
	}
	out.Job.ProgressPercent = d.integer("mc_percent")
	out.Job.RemainingMinutes = d.integer("mc_remaining_time")
	out.Job.Layer = d.integer("layer_num")
	out.Job.TotalLayers = d.integer("total_layer_num")

	temps := &out.Controls.Temperatures
	temps.Nozzle = Temperature{d.number("nozzle_temper"), d.number("nozzle_target_temper")}
	temps.Bed = Temperature{d.number("bed_temper"), d.number("bed_target_temper")}
	// The P1S has no chamber probe; its firmware reports a constant 5. Leave
	// the chamber null instead of showing that.
	out.Controls.Fans.Cooling = d.fanPercent("cooling_fan_speed")
	out.Controls.Fans.Aux = d.fanPercent("big_fan1_speed")
	out.Controls.Fans.Chamber = d.fanPercent("big_fan2_speed")
	out.Controls.Light.On = d.lightOn("chamber_light")
	if level := d.integer("spd_lvl"); level != nil {
		out.Controls.Print.SpeedLevel = optional(speedNames[*level])
	}
	out.Controls.Extruder.NozzleDiameter = d.text("nozzle_diameter")

	out.Filament.AMS = d.fields["ams"]
	out.Filament.ExternalSpool = d.fields["vt_tray"]

	out.Capabilities.Light = true
	out.Capabilities.Print = true
	out.Capabilities.Temperature = meta.SignedControls
	out.Capabilities.Fan = meta.SignedControls
	return out
}
