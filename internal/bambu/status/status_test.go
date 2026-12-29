package status

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func generic(t *testing.T, data []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// contains checks that got has every field of want.
func contains(t *testing.T, path string, want, got any) {
	t.Helper()
	w, ok := want.(map[string]any)
	if !ok {
		if !reflect.DeepEqual(want, got) {
			t.Errorf("%s = %v, want %v", path, got, want)
		}
		return
	}
	g, ok := got.(map[string]any)
	if !ok {
		t.Errorf("%s = %v, want an object", path, got)
		return
	}
	for key, value := range w {
		if _, ok := g[key]; !ok {
			t.Errorf("%s.%s is missing", path, key)
			continue
		}
		contains(t, path+"."+key, value, g[key])
	}
}

// The reference file was produced by an earlier backend that worked with the real
// printer.
func TestMatchesReference(t *testing.T) {
	raw, err := os.ReadFile("../testdata/reference.json")
	if err != nil {
		t.Fatal(err)
	}
	var reference struct {
		Status []struct {
			Reports          []json.RawMessage
			Signed           bool
			State, Dashboard json.RawMessage
		}
	}
	if err := json.Unmarshal(raw, &reference); err != nil {
		t.Fatal(err)
	}
	if len(reference.Status) == 0 {
		t.Fatal("no reference cases")
	}
	for i, c := range reference.Status {
		doc := New()
		for _, report := range c.Reports {
			root, err := Decode(report)
			if err != nil {
				t.Fatal(err)
			}
			doc.Apply(root)
		}
		state, err := doc.JSON()
		if err != nil {
			t.Fatal(err)
		}
		if got, want := generic(t, state), generic(t, c.State); !reflect.DeepEqual(got, want) {
			t.Errorf("case %d: state\n got %v\nwant %v", i, got, want)
		}

		meta := Meta{ID: "rec1", Name: "Panda", Model: "P1S", CameraURL: "/camera/x", CameraStream: "p1s", Online: true, SignedControls: c.Signed}
		if c.Signed {
			meta.ThumbnailURL, meta.JobProfile = "/t?v=1", "Profile"
		}
		out, err := json.Marshal(doc.Dashboard(meta))
		if err != nil {
			t.Fatal(err)
		}
		want := generic(t, c.Dashboard).(map[string]any)
		// Version 2 drops the flags for features that never existed.
		want["api_version"] = 2.0
		delete(want["job"].(map[string]any), "actions")
		delete(want["filament"].(map[string]any), "library")
		controls := want["controls"].(map[string]any)
		delete(controls, "motion")
		for _, name := range []string{"light", "print", "extruder"} {
			delete(controls[name].(map[string]any), "available")
		}
		capabilities := want["capabilities"].(map[string]any)
		for _, name := range []string{"motion_control", "extruder_control", "print_again", "job_rating", "filament_library"} {
			delete(capabilities, name)
		}
		contains(t, "dashboard", want, generic(t, out))
	}
}

func TestDecodeRejectsNonObjects(t *testing.T) {
	for _, bad := range []string{"", "[]", "null", "1", "{"} {
		if _, err := Decode([]byte(bad)); err == nil {
			t.Errorf("Decode(%q) succeeded", bad)
		}
	}
}

func TestKeepsLargeNumbers(t *testing.T) {
	doc := New()
	root, _ := Decode([]byte(`{"print":{"task_id":12345678901234567890,"unknown_field":{"x":1.10}}}`))
	doc.Apply(root)
	if out, _ := doc.JSON(); string(out) != `{"task_id":12345678901234567890,"unknown_field":{"x":1.10}}` {
		t.Fatalf("got %s", out)
	}
}
