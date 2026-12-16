package draw

import (
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
)

// testConfig is the configuration the fixture tests settled on (see the
// package doc for why each value).
func testConfig() settings {
	return settings{
		Config: Config{
			Tanks:             []string{"hot_water_cylinder_left", "hot_water_cylinder_right"},
			ColdFeedC:         10,
			NominalDrawShares: []float64{0.11, 0.89},
		},
		tuning: tuning{
			ShareSweepDelay:   60 * time.Second,
			BalanceSweepDelay: 8 * time.Minute,
			MaxSweepGap:       2 * time.Minute,
			MinReliableLitres: 20,
			GainKWh:           0.05,
			ThermoclineC:      40,
			Gaps:              []Gap{{Low: "lower", High: "middle"}},
		},
	}
}

func TestConfigValidates(t *testing.T) {
	if err := testConfig().Validate(); err != nil {
		t.Fatal(err)
	}
}

// The tuning in code is the one the fixture tests settled on, and valid.
func TestDefaultTuning(t *testing.T) {
	if !reflect.DeepEqual(defaultTuning, testConfig().tuning) {
		t.Errorf("default %+v, the tests' %+v", defaultTuning, testConfig().tuning)
	}
	if err := (Config{Tanks: []string{"a"}, ColdFeedC: 10, NominalDrawShares: []float64{1}}).Validate(); err != nil {
		t.Error(err)
	}
	if g := Gaps(); !reflect.DeepEqual(g, defaultTuning.Gaps) || &g[0] == &defaultTuning.Gaps[0] {
		t.Errorf("Gaps() %v: want a copy of %v", g, defaultTuning.Gaps)
	}
}

func TestConfigRefuses(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*settings)
		want string
	}{
		{"no tanks", func(c *settings) { c.Tanks = nil }, "Tanks"},
		{"empty tank", func(c *settings) { c.Tanks = []string{"a", ""} }, "Tanks"},
		{"no outlet split", func(c *settings) { c.NominalDrawShares = nil }, "NominalDrawShares"},
		{"split per tank", func(c *settings) { c.NominalDrawShares = []float64{1} }, "NominalDrawShares"},
		{"split sums to 1", func(c *settings) { c.NominalDrawShares = []float64{0.2, 0.7} }, "NominalDrawShares"},
		{"split in [0, 1]", func(c *settings) { c.NominalDrawShares = []float64{-0.5, 1.5} }, "NominalDrawShares"},
		{"duplicate tank", func(c *settings) { c.Tanks = []string{"a", "a"} }, "twice"},
		{"cold NaN", func(c *settings) { c.ColdFeedC = math.NaN() }, "ColdFeedC"},
		{"share sweep delay zero", func(c *settings) { c.ShareSweepDelay = 0 }, "ShareSweepDelay"},
		{"balance before share", func(c *settings) { c.BalanceSweepDelay = 30 * time.Second }, "BalanceSweepDelay"},
		{"sweep gap zero", func(c *settings) { c.MaxSweepGap = 0 }, "MaxSweepGap"},
		{"min litres zero", func(c *settings) { c.MinReliableLitres = 0 }, "MinReliableLitres"},
		{"gain negative", func(c *settings) { c.GainKWh = -0.1 }, "GainKWh"},
		{"gain inf", func(c *settings) { c.GainKWh = math.Inf(1) }, "GainKWh"},
		{"thermocline at cold", func(c *settings) { c.ThermoclineC = 10 }, "ThermoclineC"},
		{"no gaps", func(c *settings) { c.Gaps = nil }, "Gaps"},
		{"gap position empty", func(c *settings) { c.Gaps = []Gap{{Low: "", High: "middle"}} }, "Gaps"},
		{"gap one probe", func(c *settings) { c.Gaps = []Gap{{Low: "lower", High: "lower"}} }, "Gaps"},
		{"gap twice", func(c *settings) { c.Gaps = append(c.Gaps, c.Gaps[0]) }, "twice"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testConfig()
			tc.edit(&c)
			err := c.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate() = %v, want an error naming %q", err, tc.want)
			}
		})
	}
}
