package thermal

import (
	"math"
	"testing"
	"time"

	"github.com/sweeney/washhouse/internal/profile"
)

// The tuning in code is valid: every rule TestConfigValidate checks.
func TestDefaultTuning(t *testing.T) {
	if err := defaultTuning.validate(); err != nil {
		t.Error(err)
	}
}

func TestConfigValidate(t *testing.T) {
	if err := planConfig().Validate(); err != nil {
		t.Fatalf("plan config: %v", err)
	}
	bad := map[string]func(*settings){
		"PowerWindow zero":          func(c *settings) { c.PowerWindow = 0 },
		"PowerMinSpan zero":         func(c *settings) { c.PowerMinSpan = 0 },
		"PowerMinSpan over window":  func(c *settings) { c.PowerMinSpan = c.PowerWindow + time.Second },
		"PowerMinSamples 2":         func(c *settings) { c.PowerMinSamples = 2 },
		"PowerExclude unknown role": func(c *settings) { c.PowerExclude = []profile.Role{"pipe"} },
		"MinProbes 1":               func(c *settings) { c.MinProbes = 1 },
		"StaleAfter zero":           func(c *settings) { c.StaleAfter = 0 },
		"HeatingOnKW zero":          func(c *settings) { c.HeatingOnKW = 0 },
		"HeatingOnKW NaN":           func(c *settings) { c.HeatingOnKW = math.NaN() },
		"HeatingOnKW Inf":           func(c *settings) { c.HeatingOnKW = math.Inf(1) },
		"HeatingOffKW above on":     func(c *settings) { c.HeatingOffKW = c.HeatingOnKW + 0.1 },
		"HeatingOffKW NaN":          func(c *settings) { c.HeatingOffKW = math.NaN() },
		"HeatingOffKW -Inf":         func(c *settings) { c.HeatingOffKW = math.Inf(-1) },
		"DrawSettle zero":           func(c *settings) { c.DrawSettle = 0 },
		"SourceHold zero":           func(c *settings) { c.SourceHold = 0 },
		"UATau zero":                func(c *settings) { c.HeatLossTau = 0 },
		"UAQuiet zero":              func(c *settings) { c.HeatLossQuiet = 0 },
		"UAQuiet under window":      func(c *settings) { c.HeatLossQuiet = c.PowerWindow - time.Second },
		"UAMinDeltaK zero":          func(c *settings) { c.HeatLossMinDeltaK = 0 },
		"UAMinDeltaK NaN":           func(c *settings) { c.HeatLossMinDeltaK = math.NaN() },
		"AmbientStale zero":         func(c *settings) { c.AmbientStale = 0 },
		"no tanks":                  func(c *settings) { c.Tanks = nil },
		"tank id empty":             func(c *settings) { c.Tanks[0].DeviceID = "" },
		"tank twice":                func(c *settings) { c.Tanks[1].DeviceID = c.Tanks[0].DeviceID },
		"starting heat loss zero":   func(c *settings) { c.Tanks[0].StartingHeatLossWPerK = 0 },
		"starting heat loss NaN":    func(c *settings) { c.Tanks[0].StartingHeatLossWPerK = math.NaN() },
		"prior hours zero":          func(c *settings) { c.PriorHours = 0 },
		"prior hours Inf":           func(c *settings) { c.PriorHours = math.Inf(1) },
	}
	for name, mut := range bad {
		c := planConfig()
		mut(&c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: valid", name)
		}
		if _, err := newWithTuning(c, testEstimator(t)); err == nil {
			t.Errorf("%s: New accepted it", name)
		}
	}
	// Off may equal on (no hysteresis), and the excluded roles may be none,
	// in which case power is the sweep's own estimate and no estimator is
	// needed.
	c := planConfig()
	c.HeatingOffKW = c.HeatingOnKW
	c.PowerExclude = nil
	if _, err := newWithTuning(c, nil); err != nil {
		t.Errorf("off = on, no exclusions, no estimator: %v", err)
	}
	c = planConfig()
	if _, err := newWithTuning(c, nil); err == nil {
		t.Error("exclusions without an estimator: accepted")
	}
}
