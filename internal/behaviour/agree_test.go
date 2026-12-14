package behaviour

import (
	"math"
	"testing"
)

// agreeKeys are the document's values that check and the core packages
// both judge, with the JSON type each takes.
var agreeKeys = []struct {
	path string
	str  bool
}{
	{"cold_feed_c", false},
	{"low_hot_water_litres", false},
	{"low_hot_water_clear_margin_litres", false},
	{"cylinder.capacity_litres", false},
	{"cylinder.inner_diameter_mm", false},
	{"cylinder.dome_depth_mm", false},
	{"cylinder.water_bottom_height_mm", false},
	{"cylinder.cold_inlet_height_mm", false},
	{"cylinder.hot_outlet_height_mm", false},
	{"draw_kinds.bath_min_flow_l_per_min", false},
	{"draw_kinds.bath_min_litres", false},
	{"draw_kinds.shower_min_litres", false},
	{"draw_kinds.shower_min_flow_l_per_min", false},
	{"tanks[0].starting_heat_loss_w_per_k", false},
	{"tanks[0].starting_outlet_underread", false},
	{"tanks[0].nominal_draw_share", false},
	{"tanks[1].nominal_draw_share", false},
	{"tanks[0].probes[1].height_mm", false},
	{"meter_device_id", true},
	{"tanks[1].device_id", true},
	{"tanks[0].probes[2].role", true},
	{"tanks[0].probes[1].position", true},
	{"draw_kinds.shower_min_duration", true},
}

// agree fails unless check and the core's own validation (Engine) give
// the same verdict on the example document with path set to v. check
// mirrors the core's rules to name the key; this keeps the two copies
// from drifting: a rule check adds refuses a document the service would
// run, and a rule the core adds is reported in the code's names.
func agree(t *testing.T, path string, v any) {
	t.Helper()
	fc, err := decodeStrict([]byte(setPath(t, path, v)))
	if err != nil {
		return // refused before either runs (a type, an integer)
	}
	checkErr := fc.check()
	_, coreErr := fc.Engine()
	if (checkErr == nil) != (coreErr == nil) {
		t.Errorf("%s = %#v: check says %v, the core says %v", path, v, checkErr, coreErr)
	}
}

func TestCheckAgreesWithTheCore(t *testing.T) {
	nums := []float64{-1, 0, 0.5, 0.9999, 1, 1.5, 9, 10, 30, 45, 60, 100, 200, 1000, 1500, 1e9,
		math.SmallestNonzeroFloat64, -math.SmallestNonzeroFloat64}
	strs := []string{"", "a", "x_1", "Left/Top", "hot_water_cylinder_left", "hot_water_cylinder_right",
		"top", "bottom", "inlet", "outlet", "return", "bulk", "pipe", "0s", "1ns", "-1s", "5m", "1h"}
	for _, k := range agreeKeys {
		if k.str {
			for _, s := range strs {
				agree(t, k.path, s)
			}
			continue
		}
		for _, x := range nums {
			agree(t, k.path, x)
		}
	}
}

// FuzzCheckAgreesWithTheCore searches further: go test -fuzz
// FuzzCheckAgreesWithTheCore ./internal/behaviour.
func FuzzCheckAgreesWithTheCore(f *testing.F) {
	for i := range agreeKeys {
		f.Add(uint8(i), 0.0, "")
		f.Add(uint8(i), 1.0, "a")
	}
	f.Fuzz(func(t *testing.T, i uint8, x float64, s string) {
		k := agreeKeys[int(i)%len(agreeKeys)]
		if k.str {
			agree(t, k.path, s)
			return
		}
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return // JSON has no such number
		}
		agree(t, k.path, x)
	})
}
