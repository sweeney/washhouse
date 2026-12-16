package engine

import (
	"math"
	"strings"
	"testing"

	"github.com/sweeney/washhouse/internal/tank"
)

func TestPlanConfigValidates(t *testing.T) {
	if err := planConfig().Validate(); err != nil {
		t.Fatal(err)
	}
}

// Validate delegates to every package's config, and checks what ties them
// together.
func TestConfigRefuses(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*settings)
		want string
	}{
		{"meter", func(c *settings) { c.Meter.ShowerMinDuration = 0 }, "ShowerMinDuration"},
		{"cylinder", func(c *settings) { c.Cylinder.CapacityL = 0 }, "capacity"},
		{"estimate", func(c *settings) { c.Estimate.DrawToMM = 0 }, "drawable band"},
		{"no tanks", func(c *settings) { c.Tanks = nil }, "no tanks"},
		{"tank", func(c *settings) { c.Tanks[0].Probes = nil }, "no probes"},
		{"tank twice", func(c *settings) { c.Tanks[1] = c.Tanks[0] }, "twice"},
		{"starting heat loss", func(c *settings) { c.Tanks[0].StartingHeatLossWPerK = 0 }, "starting heat loss"},
		{"starting heat loss NaN", func(c *settings) { c.Tanks[1].StartingHeatLossWPerK = math.NaN() }, "starting heat loss"},
		{"device id with a slash", func(c *settings) { c.Tanks[0].DeviceID = "left/top" }, "[a-z0-9_-]+"},
		{"device id with a wildcard", func(c *settings) { c.Tanks[1].DeviceID = "right+" }, "[a-z0-9_-]+"},
		{"device id in capitals", func(c *settings) { c.Tanks[1].DeviceID = "Right" }, "[a-z0-9_-]+"},
		{"low hot water negative", func(c *settings) { c.LowHotWaterLitres = -1 }, "LowHotWaterLitres"},
		{"low hot water NaN", func(c *settings) { c.LowHotWaterLitres = math.NaN() }, "LowHotWaterLitres"},
		{"low hot water inf", func(c *settings) { c.LowHotWaterLitres = math.Inf(1) }, "LowHotWaterLitres"},
		{"recent draws", func(c *settings) { c.RecentDraws = 0 }, "RecentDraws"},
		{"split negative", func(c *settings) { c.Tanks[0].NominalDrawShare, c.Tanks[1].NominalDrawShare = 1.2, -0.2 }, "NominalDrawShare"},
		{"split NaN", func(c *settings) { c.Tanks[0].NominalDrawShare = math.NaN() }, "NominalDrawShare"},
		{"split sum", func(c *settings) { c.Tanks[0].NominalDrawShare, c.Tanks[1].NominalDrawShare = 0.2, 0.7 }, "NominalDrawShare"},
		{"margin negative", func(c *settings) { c.LowHotWaterClearMarginLitres = -1 }, "LowHotWaterClearMarginLitres"},
		{"margin inf", func(c *settings) { c.LowHotWaterClearMarginLitres = math.Inf(1) }, "LowHotWaterClearMarginLitres"},
		{"heartbeat zero", func(c *settings) { c.BoilerHeartbeat = 0 }, "BoilerHeartbeat"},
		{"missed heartbeats one", func(c *settings) { c.BoilerMissedHeartbeats = 1 }, "BoilerMissedHeartbeats"},
		{"missed heartbeats NaN", func(c *settings) { c.BoilerMissedHeartbeats = math.NaN() }, "BoilerMissedHeartbeats"},
		{"gap probe missing on one tank", func(c *settings) {
			c.Tanks[1].Probes = append([]tank.ProbeConfig(nil), c.Tanks[1].Probes...)
			c.Tanks[1].Probes[1].Position = "low"
		}, `tank "hot_water_cylinder_right" has no "lower" probe: the cold-layer check reads every tank's lower and middle probes`},
		{"gap upside down", func(c *settings) {
			c.Tanks[0].Probes = append([]tank.ProbeConfig(nil), c.Tanks[0].Probes...)
			c.Tanks[0].Probes[1].HeightMM = 900
		}, "below"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := planConfig()
			tc.edit(&c)
			err := c.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error mentioning %q", err, tc.want)
			}
			if _, err := newWithTuning(c); err == nil {
				t.Fatal("New accepted it")
			}
		})
	}
}

// The tuning in code is the one these tests run with, and valid.
func TestDefaultTuning(t *testing.T) {
	if defaultTuning != planConfig().tuning {
		t.Errorf("default %+v, the tests' %+v", defaultTuning, planConfig().tuning)
	}
	if err := defaultTuning.validate(); err != nil {
		t.Error(err)
	}
}
