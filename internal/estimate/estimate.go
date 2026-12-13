// Package estimate says how much hot water a tank holds, from its cylinder
// model and temperature profile: stored energy above mains temperature,
// litres at or above the usable temperature, and how many litres of mixed
// water those make. It is a port of assess() in tanktemp's avail.py, and the
// parity test pins it to that script's output.
//
// Plug flow is assumed: the top water leaves first and none of it mixes
// with the cold water entering below. Real draws mix the thermocline, so
// UsableL40Low applies a factor (0.85) to UsableL40.
//
// Only water between DrawFromMM and DrawToMM is drawable: plug flow can't
// push out water below the cold inlet. The hot outlet has an internal pipe
// up to the top of the dome (the owner, 24 Nov 2026), so the band runs to
// the top of the water: 281 to 1412 mm on the STI 210, with 17 L below it.
// avail.py counted the whole vessel; its parity test sets the band to it.
//
// ColdC is configured, and 10 °C matches the inlet probes' minimum during
// long draws in Nov 2026, but mains water cools through winter. The plan is
// to measure it: probe 1's minimum during a long metered draw.
//
// kWh here comes from the strat profile over the cylinder's slices (avail.py).
// tanktemp's own kWh reports take the top layer from probe 4 instead of the
// heat-sunk probe 5, so the two differ by a few tenths of a kWh.
//
// TODO(phase 2): TopC is the profile's value at the top of the water. The
// plan is for it to use the outlet probe's last draw peak, decayed; that
// enters through the outlet probe's reading when the profile is built (see
// package profile), so Assess needs no new input.
package estimate

import (
	"errors"
	"fmt"
	"math"

	"github.com/sweeney/washhouse/internal/cylinder"
	"github.com/sweeney/washhouse/internal/profile"
)

// KWhPerLitreK is water's heat capacity: 4.186 kJ per litre per kelvin,
// in kWh.
const KWhPerLitreK = 4.186 / 3600

// Config is the house's: the cold feed and the drawable band. Temperatures
// are in °C.
type Config struct {
	ColdC      float64 // mains (cold inlet) temperature; energy is counted above it
	DrawFromMM float64 // drawable water starts here (the cold inlet)
	DrawToMM   float64 // and ends here (the hot outlet, unless it has a dip pipe)
}

// tuning is how hot water is counted. Temperatures are in °C.
type tuning struct {
	// minC: water at or above this is hot (hot_l). At least mixC, since
	// cooler water can't make mixed water.
	minC float64
	// mixC: the temperature hot water is mixed down to at the tap; usable
	// litres are litres of water at this (the wire's usable_l40).
	mixC float64
	// lowFactor: usable_l40_low is usable_l40 times this, in (0, 1]. Plug
	// flow overstates what a real draw gets, since a draw mixes the
	// thermocline; 0.85 is avail.py's.
	lowFactor float64
}

var defaultTuning = tuning{minC: 40, mixC: 40, lowFactor: 0.85}

// Tuning is the tuning by name, and the heat capacity, as /api/v1/model
// shows them.
func Tuning() map[string]any {
	tu := defaultTuning
	return map[string]any{"heat_capacity_kwh_per_litre_k": KWhPerLitreK, "min_c": tu.minC, "mix_c": tu.mixC, "low_factor": tu.lowFactor}
}

// Validate reports the problems with c, or nil.
func (c Config) Validate() error { return c.validate(defaultTuning) }

func (c Config) validate(tu tuning) error {
	var errs []error
	for _, f := range []struct {
		name string
		v    float64
	}{
		{"cold", c.ColdC}, {"draw from", c.DrawFromMM}, {"draw to", c.DrawToMM},
	} {
		if math.IsNaN(f.v) || math.IsInf(f.v, 0) {
			errs = append(errs, fmt.Errorf("estimate: %s must be finite, got %v", f.name, f.v))
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	if !(tu.mixC > c.ColdC) {
		errs = append(errs, fmt.Errorf("estimate: cold %v °C must be below the mixed temperature, %v °C", c.ColdC, tu.mixC))
	}
	if c.DrawFromMM < 0 || !(c.DrawToMM > c.DrawFromMM) {
		errs = append(errs, fmt.Errorf("estimate: drawable band %v–%v mm must start at or above 0 and end above its start", c.DrawFromMM, c.DrawToMM))
	}
	return errors.Join(errs...)
}

// Tank is the estimate for one tank.
type Tank struct {
	KWh          float64 // energy stored above ColdC (negative if the water is colder)
	HotL         float64 // litres at or above MinC
	UsableL40    float64 // litres of MixC water the drawable HotL make with ColdC water (plug flow)
	UsableL40Low float64 // UsableL40 × LowFactor
	MeanC        float64 // volume-weighted mean temperature (over the nominal capacity)
	TopC         float64 // the profile at the top of the water
}

// Estimator assesses profiles against one cylinder and config.
type Estimator struct {
	v  *cylinder.Shape
	c  Config
	tu tuning
}

// New validates c and returns an Estimator for v.
func New(v *cylinder.Shape, c Config) (*Estimator, error) { return newEstimator(v, c, defaultTuning) }

func newEstimator(v *cylinder.Shape, c Config, tu tuning) (*Estimator, error) {
	if v == nil {
		return nil, errors.New("estimate: nil cylinder")
	}
	if err := c.validate(tu); err != nil {
		return nil, err
	}
	return &Estimator{v: v, c: c, tu: tu}, nil
}

// ColdC is the cold-feed temperature the estimator counts heat above.
func (e *Estimator) ColdC() float64 { return e.c.ColdC }

// Assess integrates the profile over the cylinder's slices.
//
// The arithmetic follows avail.py term for term. The float64() conversions
// stop the compiler fusing multiply-adds (it may on arm64), so the sums
// match avail.py bit for bit given the same slices.
func (e *Estimator) Assess(p *profile.Profile) Tank {
	c, tu := e.c, e.tu
	var kwh, hotL, mix, meanNum float64
	e.v.Each(func(s cylinder.Slice) {
		t := p.At(s.HeightMM)
		meanNum += float64(t * s.Litres)
		kwh += float64(float64(s.Litres*(t-c.ColdC)) * KWhPerLitreK)
		if t >= tu.minC {
			hotL += s.Litres
			if c.DrawFromMM <= s.HeightMM && s.HeightMM < c.DrawToMM {
				mix += float64(s.Litres*(t-c.ColdC)) / (tu.mixC - c.ColdC)
			}
		}
	})
	return Tank{
		KWh:       kwh,
		HotL:      hotL,
		UsableL40: mix,
		// avail.py has no low estimate; it is mix40 × 0.85 in its report.
		UsableL40Low: mix * tu.lowFactor,
		// avail.py divides by the nominal capacity, not the summed slices.
		MeanC: meanNum / e.v.Params().CapacityL,
		TopC:  p.At(e.v.Summary().TopMM),
	}
}
