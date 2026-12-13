package behaviour

import (
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sweeney/washhouse/internal/draw"
	"github.com/sweeney/washhouse/internal/engine"
	"github.com/sweeney/washhouse/internal/estimate"
	"github.com/sweeney/washhouse/internal/meter"
	"github.com/sweeney/washhouse/internal/profile"
	"github.com/sweeney/washhouse/internal/tank"
	"github.com/sweeney/washhouse/internal/thermal"
	"github.com/sweeney/washhouse/internal/vessel"
)

const examplePath = "../../testdata/behaviour.example.json"

// planConfig is internal/engine's planConfig (its helpers_test.go says
// where each value comes from), repeated here so the example file is
// checked against it.
func planConfig() engine.Config {
	const left, right = "hot_water_cylinder_left", "hot_water_cylinder_right"
	probes := func(upper profile.Role) []tank.ProbeConfig {
		return []tank.ProbeConfig{
			{Position: "bottom", Role: profile.RoleInlet, HeightMM: 265},
			{Position: "lower", Role: profile.RoleBulk, HeightMM: 400},
			{Position: "middle", Role: profile.RoleBulk, HeightMM: 825},
			{Position: "upper", Role: upper, HeightMM: 945},
			{Position: "top", Role: profile.RoleOutlet, HeightMM: 1215},
		}
	}
	return engine.Config{
		Meter: meter.Config{DeviceID: "hot_water_meter", BathFlowLPerMin: 10, BathMinLitres: 20,
			ShowerMinLitres: 20, ShowerMinDuration: 180 * time.Second, ShowerMinFlowLPerMin: 3},
		Vessel:   vessel.Params{CapacityL: 200, InnerDiameterMM: 460, DomeDepthMM: 60, Z0MM: 150},
		Estimate: estimate.Config{ColdC: 10, DrawFromMM: 281, DrawToMM: 1412},
		Tanks:    []tank.Config{{DeviceID: left, Probes: probes(profile.RoleBulk), PriorOutletUnderread: 0.16}, {DeviceID: right, Probes: probes(profile.RoleReturn), PriorOutletUnderread: 0.17}},
		Thermal: thermal.Config{
			Tanks: []thermal.TankConfig{{DeviceID: left, PriorUAWPerK: 4}, {DeviceID: right, PriorUAWPerK: 4}}},
		Draw:               draw.Config{Tanks: []string{left, right}, ColdC: 10, OutletSplit: []float64{0.11, 0.89}},
		OutletSplit:        []float64{0.11, 0.89},
		LowHotWaterL:       30,
		LowHotWaterMarginL: 10,
	}
}

func readExample(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(examplePath)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestExampleConfigIsThePlans(t *testing.T) {
	fc, got, err := Load(strings.NewReader(readExample(t)))
	if err != nil {
		t.Fatal(err)
	}
	if want := planConfig(); !reflect.DeepEqual(got, want) {
		t.Errorf("example config\n got %+v\nwant %+v", got, want)
	}
	if fc.AmbientTopic != "house/state/devices/climate_groundfloor_boiler-room" {
		t.Errorf("ambient topic %q", fc.AmbientTopic)
	}
	if got, want := fc.Fresh(), (Freshness{Ahead: 90 * time.Second, Stale: 90 * time.Second, Silence: 2 * time.Minute}); got != want {
		t.Errorf("freshness %+v, want %+v", got, want)
	}
}

func TestConfigIsStrict(t *testing.T) {
	ex := readExample(t)
	for _, tc := range []struct {
		name     string
		from, to string // replace from with to in the example
		want     string
	}{
		{"unknown key", `"low_hot_water_margin_l": 10,`, `"low_hot_water_margin_l": 10, "colour": "blue",`, "colour"},
		{"unknown nested key", `"z0_mm": 150`, `"z0_mm": 150, "wall_mm": 3`, "wall_mm"},
		{"unknown probe key", `{"position": "top", "role": "outlet", "height_mm": 1215}`,
			`{"position": "top", "role": "outlet", "height_mm": 1215, "rom": "x"}`, "rom"},
		{"duplicate key", `"low_hot_water_margin_l": 10,`, `"low_hot_water_margin_l": 10, "low_hot_water_margin_l": 40,`, "duplicate"},
		{"duplicate key ignoring case", `"low_hot_water_margin_l": 10,`, `"low_hot_water_margin_l": 10, "Low_Hot_Water_Margin_L": 40,`, "duplicate"},
		{"missing key", `"cold_c": 10,`, ``, "cold_c"},
		{"missing nested key", `"bath_min_litres": 20,`, ``, "bath_min_litres"},
		{"missing probe key", `{"position": "top", "role": "outlet", "height_mm": 1215}`, `{"position": "top", "role": "outlet"}`, "height_mm"},
		{"duration as a number", `"shower_min_duration": "180s",`, `"shower_min_duration": 180,`, "shower_min_duration"},
		{"bad duration", `"shower_min_duration": "180s",`, `"shower_min_duration": "three minutes",`, "shower_min_duration"},
		{"null", `"low_hot_water_l": 30,`, `"low_hot_water_l": null,`, "low_hot_water_l"},
		{"unknown role", `"role": "return"`, `"role": "flow"`, "flow"},
		{"invalid value", `"draw_to_mm": 1412`, `"draw_to_mm": 100`, "drawable band"},
		{"no tanks", ex[strings.Index(ex, `"tanks": [`):strings.Index(ex, `"meter": {`)], `"tanks": [], `, "no tanks"},
		{"trailing data", "}\n", "} {}\n", "after"},
		{"missing margin", `"low_hot_water_margin_l": 10,`, ``, "low_hot_water_margin_l"},
		{"missing outlet split", `"outlet_split": 0.89,`, ``, "outlet_split"},
		{"split not summing to 1", `"outlet_split": 0.89,`, `"outlet_split": 0.8,`, "OutletSplit"},
		{"no middle probe", `{"position": "middle", "role": "bulk", "height_mm": 825},`, ``, "cold-layer check"},
		{"missing freshness", `"silence": "2m"`, `"silence_x": "2m"`, "silence"},
		{"no silence", `"silence": "2m"`, `"silence": "0s"`, "silence"},
		{"no ahead", `"ahead": "90s"`, `"ahead": "0s"`, "ahead"},
		{"negative stale", `"stale": "90s"`, `"stale": "-1s"`, "stale"},
		{"a key now in code", `"bath_min_litres": 20,`, `"bath_min_litres": 20, "draw_end": "60s",`, "draw_end"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(ex, tc.from) {
				t.Fatalf("%q isn't in the example", tc.from)
			}
			s := strings.Replace(ex, tc.from, tc.to, 1)
			if tc.name == "trailing data" {
				s = strings.TrimRight(ex, "\n") + " {}\n"
			}
			_, _, err := Load(strings.NewReader(s))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error mentioning %q", err, tc.want)
			}
		})
	}
}
