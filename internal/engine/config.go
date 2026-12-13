package engine

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"time"

	"github.com/sweeney/washhouse/internal/draw"
	"github.com/sweeney/washhouse/internal/estimate"
	"github.com/sweeney/washhouse/internal/meter"
	"github.com/sweeney/washhouse/internal/tank"
	"github.com/sweeney/washhouse/internal/thermal"
	"github.com/sweeney/washhouse/internal/vessel"
)

// Config is the house's: each package's own config, the outlet split and
// the owner's low-water line. It has no defaults; Validate refuses what is
// missing or inconsistent.
type Config struct {
	Meter    meter.Config
	Vessel   vessel.Params // every cylinder's shape (the house's are the same model)
	Estimate estimate.Config
	// Tanks: each cylinder's probes. Their order is the order the state,
	// and every draw's attribution, list them; Thermal.Tanks and
	// Draw.Tanks must name the same cylinders in the same order, and
	// Draw.OutletSplit must be OutletSplit.
	Tanks   []tank.Config
	Thermal thermal.Config
	Draw    draw.Config
	// OutletSplit: a nominal fraction of every litre drawn that each tank
	// gives, in Tanks order, summing to 1. Only the draw attribution uses
	// it, as the fallback when a reheat masks the measured shares (package
	// draw). The real split moves with the tanks' temperatures (a hot tank
	// takes more), so the system's usable litres don't use it: they are the
	// tanks' summed (doc.go).
	OutletSplit []float64
	// LowHotWaterL and LowHotWaterMarginL: low_hot_water sets when the
	// system's usable_l40_low falls below LowHotWaterL (litres of 40 °C
	// water) and clears when it rises above LowHotWaterL +
	// LowHotWaterMarginL, so it doesn't flip on every sweep near the line.
	LowHotWaterL       float64
	LowHotWaterMarginL float64
}

// tuning is the engine's own judgement: of the programmer, of a tank's
// faults and of a cold system. Its fields keep the names they had as
// config.
type tuning struct {
	// BoilerHeartbeat: boiler-sensor's heartbeat interval, used when a
	// heartbeat doesn't carry its own (config.heartbeat_ms): 15 min, its
	// heartbeat_ms of 900000. BoilerMissedHeartbeats: HW and CH are
	// unknown once event time is more than this many intervals past the
	// last heartbeat or event: two missed heartbeats and half of the next.
	BoilerHeartbeat        time.Duration
	BoilerMissedHeartbeats float64
	// RecentDraws: how many ended draws Recent keeps: a day is a few dozen
	// draws.
	RecentDraws int
	// TankFaultAfter: a tank blind (not estimated) for this long is lost
	// (tank_lost); a blip of a few failed sweeps is no loss.
	// TankRestoreAfter: a lost tank estimated again for this long is
	// restored (tank_restored); a restore must hold.
	TankFaultAfter   time.Duration
	TankRestoreAfter time.Duration
	// The system is cold when every tank's mean is at most ColdOnK above
	// the room, smoothed with time constant ColdAmbientTau, and stays cold
	// until one is more than ColdOnK + ColdMarginK above it. The boiler
	// room swings 5 K within three hours, and a tank answers it over about
	// two days, so the room is smoothed over half a day. ColdOnK and
	// ColdMarginK are provisional until a tank has been seen at room
	// temperature.
	ColdOnK        float64
	ColdMarginK    float64
	ColdAmbientTau time.Duration
}

var defaultTuning = tuning{
	BoilerHeartbeat:        15 * time.Minute,
	BoilerMissedHeartbeats: 2.5,
	RecentDraws:            50,
	TankFaultAfter:         5 * time.Minute,
	TankRestoreAfter:       2 * time.Minute,
	ColdOnK:                3,
	ColdMarginK:            2,
	ColdAmbientTau:         12 * time.Hour,
}

// settings is what an Engine runs with: the house's config and the
// tuning.
type settings struct {
	Config
	tuning
}

// Validate reports the problems with both, or nil.
func (s settings) Validate() error { return errors.Join(s.Config.Validate(), s.validate()) }

// validate reports the problems with tu, or nil.
func (tu tuning) validate() error {
	var errs []error
	add := func(err error) { errs = append(errs, err) }
	if tu.TankFaultAfter <= 0 || tu.TankRestoreAfter <= 0 {
		add(fmt.Errorf("engine: tank fault after %v and restore after %v must both be above 0", tu.TankFaultAfter, tu.TankRestoreAfter))
	}
	if tu.BoilerHeartbeat <= 0 {
		add(fmt.Errorf("engine: BoilerHeartbeat %v must be above 0", tu.BoilerHeartbeat))
	}
	if math.IsNaN(tu.BoilerMissedHeartbeats) || math.IsInf(tu.BoilerMissedHeartbeats, 0) || !(tu.BoilerMissedHeartbeats > 1) {
		add(fmt.Errorf("engine: BoilerMissedHeartbeats %v must be finite and above 1", tu.BoilerMissedHeartbeats))
	}
	if math.IsNaN(tu.ColdOnK) || math.IsInf(tu.ColdOnK, 0) || !(tu.ColdOnK > 0) {
		add(fmt.Errorf("engine: ColdOnK %v must be finite and above 0", tu.ColdOnK))
	}
	if math.IsNaN(tu.ColdMarginK) || math.IsInf(tu.ColdMarginK, 0) || tu.ColdMarginK < 0 {
		add(fmt.Errorf("engine: ColdMarginK %v must be finite and at or above 0", tu.ColdMarginK))
	}
	if tu.ColdAmbientTau <= 0 {
		add(fmt.Errorf("engine: ColdAmbientTau %v must be above 0", tu.ColdAmbientTau))
	}
	if tu.RecentDraws < 1 {
		add(fmt.Errorf("engine: RecentDraws %d must be at least 1", tu.RecentDraws))
	}
	return errors.Join(errs...)
}

// deviceID is a device id: its key in devices_<site>, and a segment of
// washhouse's tank topic (docs/WIRE.md).
var deviceID = regexp.MustCompile(`^[a-z0-9_-]+$`)

// Validate reports the problems with c, or nil.
func (c Config) Validate() error {
	var errs []error
	add := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}
	add(c.Meter.Validate())
	add(c.Vessel.Validate())
	add(c.Estimate.Validate())
	if len(c.Tanks) == 0 {
		add(errors.New("engine: no tanks configured"))
	}
	var ids []string
	for _, tc := range c.Tanks {
		add(tc.Validate())
		if tc.DeviceID != "" && !deviceID.MatchString(tc.DeviceID) {
			add(fmt.Errorf("engine: tank %q: a device id must match [a-z0-9_-]+, since it is a topic segment", tc.DeviceID))
		}
		if slices.Contains(ids, tc.DeviceID) {
			add(fmt.Errorf("engine: tank %q configured twice", tc.DeviceID))
		}
		ids = append(ids, tc.DeviceID)
	}
	add(c.Thermal.Validate())
	var thermalIDs []string
	for _, tc := range c.Thermal.Tanks {
		thermalIDs = append(thermalIDs, tc.DeviceID)
	}
	if !slices.Equal(thermalIDs, ids) {
		add(fmt.Errorf("engine: thermal tanks %v must be the tanks %v, in order", thermalIDs, ids))
	}
	add(c.Draw.Validate())
	if !slices.Equal(c.Draw.Tanks, ids) {
		add(fmt.Errorf("engine: draw tanks %v must be the tanks %v, in order", c.Draw.Tanks, ids))
	}
	// The estimate and the attribution count heat alike.
	if !slices.Equal(c.Draw.OutletSplit, c.OutletSplit) {
		add(fmt.Errorf("engine: draw outlet split %v must be the outlet split %v", c.Draw.OutletSplit, c.OutletSplit))
	}
	if c.Draw.ColdC != c.Estimate.ColdC {
		add(fmt.Errorf("engine: draw cold %v °C must be the estimate's %v °C", c.Draw.ColdC, c.Estimate.ColdC))
	}
	// Every tank has both probes of every gap the cold-layer check reads
	// (package draw's, fixed in code: lower and middle), the low one below
	// the high one.
	for _, g := range draw.Gaps() {
		for _, tc := range c.Tanks {
			lo, okLo := probeAt(tc, g.Low)
			hi, okHi := probeAt(tc, g.High)
			for _, x := range []struct {
				pos string
				ok  bool
			}{{g.Low, okLo}, {g.High, okHi}} {
				if !x.ok {
					add(fmt.Errorf("engine: tank %q has no %q probe: the cold-layer check reads every tank's %s and %s probes", tc.DeviceID, x.pos, g.Low, g.High))
				}
			}
			if okLo && okHi && lo.HeightMM > 0 && hi.HeightMM > 0 && !(lo.HeightMM < hi.HeightMM) {
				add(fmt.Errorf("engine: tank %q's gap probe %q (%v mm) must be below %q (%v mm)", tc.DeviceID, g.Low, lo.HeightMM, g.High, hi.HeightMM))
			}
		}
	}
	if len(c.OutletSplit) != len(c.Tanks) {
		add(fmt.Errorf("engine: OutletSplit has %d fractions for %d tanks", len(c.OutletSplit), len(c.Tanks)))
	} else {
		sum := 0.0
		for _, x := range c.OutletSplit {
			if math.IsNaN(x) || x < 0 || x > 1 {
				add(fmt.Errorf("engine: OutletSplit %v: each fraction must be in [0, 1]", c.OutletSplit))
			}
			sum += x
		}
		if math.Abs(sum-1) > 1e-9 {
			add(fmt.Errorf("engine: OutletSplit %v sums to %v, not 1", c.OutletSplit, sum))
		}
	}
	if math.IsNaN(c.LowHotWaterL) || math.IsInf(c.LowHotWaterL, 0) || c.LowHotWaterL < 0 {
		add(fmt.Errorf("engine: LowHotWaterL %v must be finite and at or above 0", c.LowHotWaterL))
	}
	if math.IsNaN(c.LowHotWaterMarginL) || math.IsInf(c.LowHotWaterMarginL, 0) || c.LowHotWaterMarginL < 0 {
		add(fmt.Errorf("engine: LowHotWaterMarginL %v must be finite and at or above 0", c.LowHotWaterMarginL))
	}
	return errors.Join(errs...)
}

// probeAt is tank tc's probe at position.
func probeAt(tc tank.Config, position string) (tank.ProbeConfig, bool) {
	for _, p := range tc.Probes {
		if p.Position == position {
			return p, true
		}
	}
	return tank.ProbeConfig{}, false
}
