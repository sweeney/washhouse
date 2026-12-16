package draw

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"time"
)

// Config is the house's: its cylinders, the mains temperature and the
// pipework's split. It has no defaults.
type Config struct {
	// Tanks: the cylinders' device IDs, in the order attributions list
	// them. Every draw is attributed over all of them.
	Tanks []string
	// ColdFeedC: the mains temperature, T_cold. A litre from a tank's outlet
	// carries estimate.KWhPerLitreK × (outlet peak − ColdFeedC).
	ColdFeedC float64
	// NominalDrawShares: the fraction of every litre each tank gives through the
	// merged outlet (the pipework's split, in Tanks order; summing to 1).
	// When the shares are withheld (a reheat, or HW unknown, so the split
	// the probes give measures the coil), the delivered temperature and
	// the heat balance weight the outlet peaks by this instead. The engine
	// sets it from its own NominalDrawShares.
	NominalDrawShares []float64
}

// tuning is which sweeps attribution reads and when it doubts them. Its
// fields keep the names they had as config. The package doc gives the
// evidence for each.
type tuning struct {
	// ShareSweepDelay: the share sweep is each tank's first sweep at or after
	// the last litre + ShareSweepDelay: long enough for the probes' 1–43 s
	// lag. Outlet peaks and inlet drops come from it, the draw's end is
	// given once every tank has it (StageEnded), and the shares fall back
	// to it when the balance sweep is cut short (shares_early).
	ShareSweepDelay time.Duration
	// BalanceSweepDelay: the balance sweep is each tank's first sweep at or
	// after the last litre + BalanceSweepDelay, at least ShareSweepDelay. The
	// shares, the energy used and the heat-balance volume come from it: a
	// tank's lower probe keeps falling for minutes after a big draw, so the
	// heat lost reads short (and the split wrong) until then.
	BalanceSweepDelay time.Duration
	// MaxSweepGap: a tank whose before sweep is older than this before the
	// first litre, or whose share or balance sweep comes more than this
	// after its target, is not reporting for that sweep (four missed 30 s
	// sweeps). It also bounds how long a pending draw waits.
	MaxSweepGap time.Duration
	// MinReliableLitres: a heat balance on a smaller draw is unreliable: on
	// 1–6 L draws it reads 3–5× too high, from the inlet probe's transient
	// dip.
	MinReliableLitres float64
	// GainKWh: a tank whose stored energy rose by more than this across the
	// draw (before sweep to balance sweep) gained heat, so a reheat masked
	// the draw: about a litre's worth; 0 would mean any rise.
	GainKWh float64
	// ThermoclineC and Gaps: at the before sweep, a tank whose Low probe
	// reads below ThermoclineC while its High probe reads at or above it
	// has its cold layer between the two, where the profile can't see it
	// move (T_min, 40 °C; lower to middle is a gap of about 71 L in the
	// 460 mm bore). Every pair in Gaps is checked, and every tank must have
	// both probes of each (the engine checks that, through Gaps).
	ThermoclineC float64
	Gaps         []Gap
}

var defaultTuning = tuning{
	ShareSweepDelay:   60 * time.Second,
	BalanceSweepDelay: 8 * time.Minute,
	MaxSweepGap:       2 * time.Minute,
	MinReliableLitres: 20,
	GainKWh:           0.05,
	ThermoclineC:      40,
	Gaps:              []Gap{{Low: "lower", High: "middle"}},
}

// Tuning is the tuning by name, durations in seconds, as /api/v1/model
// shows it.
func Tuning() map[string]any {
	tu := defaultTuning
	gaps := []map[string]string{}
	for _, g := range tu.Gaps {
		gaps = append(gaps, map[string]string{"low": g.Low, "high": g.High})
	}
	return map[string]any{
		"share_settle_s": tu.ShareSweepDelay.Seconds(), "balance_settle_s": tu.BalanceSweepDelay.Seconds(),
		"max_sweep_gap_s": tu.MaxSweepGap.Seconds(), "min_reliable_litres": tu.MinReliableLitres,
		"gain_kwh": tu.GainKWh, "thermocline_c": tu.ThermoclineC, "gaps": gaps,
	}
}

// Gaps is the probe pairs the cold-layer check reads: every tank needs
// both probes of each.
func Gaps() []Gap { return slices.Clone(defaultTuning.Gaps) }

// settings is what attribution runs with: the house's config and the
// tuning.
type settings struct {
	Config
	tuning
}

// Gap names two probes by position (tanktemp's sensor positions, such as
// "lower" and "middle"), Low below High. Positions, not heights: a height
// re-measured by a millimetre must not silently stop the check. The engine
// checks that every tank has both positions.
type Gap struct {
	Low, High string
}

// Validate reports the problems with c and the tuning, or nil.
func (c Config) Validate() error { return settings{c, defaultTuning}.Validate() }

// Validate reports the problems with c, or nil.
func (c settings) Validate() error {
	var errs []error
	if len(c.Tanks) == 0 {
		errs = append(errs, errors.New("no Tanks set: at least one tank is needed"))
	}
	seen := map[string]bool{}
	for _, id := range c.Tanks {
		if id == "" {
			errs = append(errs, errors.New("a device id in Tanks is empty"))
		}
		if seen[id] {
			errs = append(errs, fmt.Errorf("%q listed twice in Tanks", id))
		}
		seen[id] = true
	}
	finite := func(name string, v float64) bool {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			errs = append(errs, fmt.Errorf("%s %v: must be finite", name, v))
			return false
		}
		return true
	}
	finite("ColdFeedC", c.ColdFeedC)
	if c.ShareSweepDelay <= 0 {
		errs = append(errs, fmt.Errorf("ShareSweepDelay %v: must be > 0", c.ShareSweepDelay))
	}
	if c.BalanceSweepDelay < c.ShareSweepDelay {
		errs = append(errs, fmt.Errorf("BalanceSweepDelay %v: must be at least ShareSweepDelay %v", c.BalanceSweepDelay, c.ShareSweepDelay))
	}
	if c.MaxSweepGap <= 0 {
		errs = append(errs, fmt.Errorf("MaxSweepGap %v: must be > 0", c.MaxSweepGap))
	}
	if finite("MinReliableLitres", c.MinReliableLitres) && !(c.MinReliableLitres > 0) {
		errs = append(errs, fmt.Errorf("MinReliableLitres %v: must be > 0", c.MinReliableLitres))
	}
	if finite("GainKWh", c.GainKWh) && c.GainKWh < 0 {
		errs = append(errs, fmt.Errorf("GainKWh %v: must be >= 0", c.GainKWh))
	}
	if finite("ThermoclineC", c.ThermoclineC) && !(c.ThermoclineC > c.ColdFeedC) {
		errs = append(errs, fmt.Errorf("ThermoclineC %v: must be above ColdFeedC %v", c.ThermoclineC, c.ColdFeedC))
	}
	if len(c.Gaps) == 0 {
		errs = append(errs, errors.New("no Gaps set: at least one pair of gap probes is needed"))
	}
	seenGap := map[Gap]bool{}
	for _, g := range c.Gaps {
		if g.Low == "" || g.High == "" || g.Low == g.High {
			errs = append(errs, fmt.Errorf("the pair %q–%q in Gaps must name two different probe positions", g.Low, g.High))
		}
		if seenGap[g] {
			errs = append(errs, fmt.Errorf("the pair %q–%q listed twice in Gaps", g.Low, g.High))
		}
		seenGap[g] = true
	}
	if len(c.NominalDrawShares) != len(c.Tanks) {
		errs = append(errs, fmt.Errorf("NominalDrawShares has %d fractions for %d Tanks", len(c.NominalDrawShares), len(c.Tanks)))
	} else {
		sum := 0.0
		for _, x := range c.NominalDrawShares {
			if !(x >= 0 && x <= 1) {
				errs = append(errs, fmt.Errorf("NominalDrawShares %v: each fraction must be in [0, 1]", c.NominalDrawShares))
				break
			}
			sum += x
		}
		if math.Abs(sum-1) > 1e-9 {
			errs = append(errs, fmt.Errorf("NominalDrawShares %v sums to %v, not 1", c.NominalDrawShares, sum))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("draw config: %w", errors.Join(errs...))
	}
	return nil
}
