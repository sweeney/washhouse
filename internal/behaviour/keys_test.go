package behaviour

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
)

// setPath sets the value at path (a.b[1].c) in the example document.
func setPath(t *testing.T, path string, v any) string {
	t.Helper()
	b, err := os.ReadFile(examplePath)
	if err != nil {
		t.Fatal(err)
	}
	var doc any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(path, ".")
	cur := doc
	for i, p := range parts {
		name, idx := p, -1
		if j := strings.Index(p, "["); j >= 0 {
			name = p[:j]
			n, err := strconv.Atoi(strings.TrimSuffix(p[j+1:], "]"))
			if err != nil {
				t.Fatal(err)
			}
			idx = n
		}
		m := cur.(map[string]any)
		if _, ok := m[name]; !ok {
			t.Fatalf("%s: no %q", path, name)
		}
		last := i == len(parts)-1
		if idx < 0 {
			if last {
				m[name] = v
				break
			}
			cur = m[name]
			continue
		}
		xs := m[name].([]any)
		if last {
			xs[idx] = v
			break
		}
		cur = xs[idx]
	}
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// A refused value is reported by the key the operator edits, with its
// path, not by the code's field names: with no reload, the check before a
// restart is the operator's only guide.
func TestARefusedValueNamesItsKey(t *testing.T) {
	for _, tc := range []struct {
		path string
		v    any
		want string // in the error; defaults to path
	}{
		{"meter_device_id", "", ""},
		{"cold_feed_c", 45, ""},
		{"low_hot_water_litres", -1, ""},
		{"low_hot_water_clear_margin_litres", -1, ""},
		{"cylinder.capacity_litres", 0, ""},
		{"cylinder.inner_diameter_mm", 0, ""},
		{"cylinder.dome_depth_mm", 0, ""},
		{"cylinder.dome_depth_mm", 60.5, ""},
		{"cylinder.dome_depth_mm", 1000, ""},
		{"cylinder.water_bottom_height_mm", -1, ""},
		{"cylinder.capacity_litres", 1, ""},
		{"cylinder.cold_inlet_height_mm", 1500, "cylinder.cold_inlet_height_mm"},
		{"cylinder.cold_inlet_height_mm", -1, ""},
		{"draw_kinds.bath_min_flow_l_per_min", 0, ""},
		{"draw_kinds.bath_min_litres", 0, ""},
		{"draw_kinds.shower_min_litres", 0, ""},
		{"draw_kinds.shower_min_duration", "0s", ""},
		{"draw_kinds.shower_min_flow_l_per_min", 0, ""},
		{"tanks[0].device_id", "Left/Top", ""},
		{"tanks[1].device_id", "hot_water_cylinder_left", ""},
		{"tanks[1].starting_heat_loss_w_per_k", 0, ""},
		{"tanks[0].starting_outlet_underread", 1.2, ""},
		{"tanks[1].nominal_draw_share", 1.5, ""},
		{"tanks[1].nominal_draw_share", 0.5, "nominal_draw_share"},
		{"tanks[0].probes[2].role", "pipe", ""},
		{"tanks[0].probes[1].height_mm", -1, ""},
		{"tanks[0].probes[1].position", "", ""},
		{"tanks[0].probes[1].position", "bottom", ""},
		{"tanks[0].probes[1].position", "a", "tanks[0].probes: no \"lower\" probe"},
		{"tanks[0].probes[1].height_mm", 1000, ""},
	} {
		want := tc.want
		if want == "" {
			want = tc.path
		}
		_, _, err := Load(strings.NewReader(setPath(t, tc.path, tc.v)))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s = %v: got %v, want an error naming %s", tc.path, tc.v, err, want)
		}
	}
}
