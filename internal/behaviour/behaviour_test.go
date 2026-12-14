package behaviour

import (
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sweeney/washhouse/internal/cylinder"
	"github.com/sweeney/washhouse/internal/engine"
	"github.com/sweeney/washhouse/internal/estimate"
	"github.com/sweeney/washhouse/internal/meter"
	"github.com/sweeney/washhouse/internal/profile"
	"github.com/sweeney/washhouse/internal/tank"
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
		Meter: meter.Config{DeviceID: "hot_water_meter", BathMinFlowLPerMin: 10, BathMinLitres: 20,
			ShowerMinLitres: 20, ShowerMinDuration: 180 * time.Second, ShowerMinFlowLPerMin: 3},
		Cylinder: cylinder.Params{CapacityL: 200, InnerDiameterMM: 460, DomeDepthMM: 60, WaterBottomHeightMM: 150},
		Estimate: estimate.Config{ColdFeedC: 10, DrawFromMM: 281, DrawToMM: 1412},
		Tanks: []engine.TankConfig{
			{Config: tank.Config{DeviceID: left, Probes: probes(profile.RoleBulk), StartingOutletUnderread: 0.16}, StartingHeatLossWPerK: 4, NominalDrawShare: 0.11},
			{Config: tank.Config{DeviceID: right, Probes: probes(profile.RoleReturn), StartingOutletUnderread: 0.17}, StartingHeatLossWPerK: 4, NominalDrawShare: 0.89},
		},
		LowHotWaterLitres:            30,
		LowHotWaterClearMarginLitres: 10,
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
	if fc.RoomTemperatureTopic != "house/state/devices/climate_groundfloor_boiler-room" {
		t.Errorf("room temperature topic %q", fc.RoomTemperatureTopic)
	}
}

func TestConfigIsStrict(t *testing.T) {
	ex := readExample(t)
	for _, tc := range []struct {
		name     string
		from, to string // replace from with to in the example
		want     string
	}{
		{"unknown key", `"cold_feed_c": 10,`, `"cold_feed_c": 10, "colour": "blue",`, "colour"},
		{"unknown nested key", `"water_bottom_height_mm": 150,`, `"water_bottom_height_mm": 150, "wall_mm": 3,`, "wall_mm"},
		{"unknown probe key", `{"position": "top", "role": "outlet", "height_mm": 1215}`,
			`{"position": "top", "role": "outlet", "height_mm": 1215, "rom": "x"}`, "rom"},
		{"duplicate key", `"cold_feed_c": 10,`, `"cold_feed_c": 10, "cold_feed_c": 12,`, "duplicate"},
		{"duplicate key ignoring case", `"cold_feed_c": 10,`, `"cold_feed_c": 10, "Cold_Feed_C": 12,`, "duplicate"},
		{"missing key", `"cold_feed_c": 10,`, ``, "cold_feed_c"},
		{"missing nested key", `"bath_min_litres": 20,`, ``, "bath_min_litres"},
		{"missing probe key", `{"position": "top", "role": "outlet", "height_mm": 1215}`, `{"position": "top", "role": "outlet"}`, "height_mm"},
		{"duration as a number", `"shower_min_duration": "180s",`, `"shower_min_duration": 180,`, "shower_min_duration"},
		{"bad duration", `"shower_min_duration": "180s",`, `"shower_min_duration": "three minutes",`, "shower_min_duration"},
		{"null", `"low_hot_water_litres": 30,`, `"low_hot_water_litres": null,`, "low_hot_water_litres"},
		{"unknown role", `"role": "return"`, `"role": "flow"`, "flow"},
		{"invalid value", `"hot_outlet_height_mm": 1412`, `"hot_outlet_height_mm": 100`, "drawable band"},
		{"no tanks", ex[strings.Index(ex, `"tanks": [`):strings.LastIndex(ex, "\n}")], `"tanks": []`, "no tanks"},
		{"trailing data", "}\n", "} {}\n", "after"},
		{"missing margin", `"low_hot_water_clear_margin_litres": 10,`, ``, "low_hot_water_clear_margin_litres"},
		{"missing draw share", `"nominal_draw_share": 0.89,`, ``, "nominal_draw_share"},
		{"shares not summing to 1", `"nominal_draw_share": 0.89,`, `"nominal_draw_share": 0.8,`, "tanks[].nominal_draw_share: the tanks' shares sum to"},
		{"no middle probe", `{"position": "middle", "role": "bulk", "height_mm": 825},`, ``, "cold-layer check"},
		{"a key now in code", `"bath_min_litres": 20,`, `"bath_min_litres": 20, "draw_end": "60s",`, "draw_end"},
		{"an old name", `"cold_feed_c": 10,`, `"cold_c": 10,`, "cold_c"},
		// The rules across keys:
		{"device id not a topic segment", `"device_id": "hot_water_cylinder_left"`, `"device_id": "Left/Top"`, "[a-z0-9_-]+"},
		{"device id twice", `"device_id": "hot_water_cylinder_right"`, `"device_id": "hot_water_cylinder_left"`, "tanks[1].device_id: \"hot_water_cylinder_left\" is another tank's"},
		{"probe position twice", `{"position": "upper", "role": "return", "height_mm": 945}`,
			`{"position": "middle", "role": "return", "height_mm": 945}`, `tanks[1].probes[3].position: "middle" is another probe's`},
		{"inlet above the outlet", `"cold_inlet_height_mm": 281`, `"cold_inlet_height_mm": 1500`, "drawable band"},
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
