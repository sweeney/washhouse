// Package thermal follows each cylinder's heat: its power (dE/dt), its state
// (heating, drawing, cooling or unknown), the source of any heating (the
// programmer's HW or CH channel), and an online fit of its standing loss in
// W/K against the boiler room.
//
// It is pure: no I/O, no goroutines, no wall clock. Time is event time, from
// the inputs: tanktemp's sweep timestamps, the programmer's switch times, the
// boiler-room climate readings and the meter's draw times (and Tick, which
// the caller drives). Feed inputs in arrival order; each call returns the
// events it decided. The thresholds are the package's tuning (defaultTuning).
//
// The rules, and where they come from:
//   - power: the least-squares slope of the tank's energy over the last
//     PowerWindow of sweeps (they come every 10–30 s, quantised to 1/16 °C).
//     The energy is the estimate's, but from the probes whose roles are not
//     in PowerExclude: the inlet (probe 1) and outlet (probe 5) sit on
//     fittings and answer to flow, sub-litre draws the meter can't count
//     included, more than to heat in the water (HOT-WATER-SYSTEM.md §1).
//     With them in, a CH-only spell that heats nothing (ch-only-no-heat)
//     shows +1.5–2 kW on the right tank after small draws; without them it
//     shows none, and reheats look the same. Over a whole reheat or night
//     the two energies change alike. When the set of usable probes changes
//     the energy steps for no physical reason, so the window starts again.
//     After a draw, power is unknown until PowerWaitAfterDraw has passed (the
//     inlet plume settling and the probes' lag, 12 min from the 50 L
//     shower); then the window starts again from there, so power is known
//     again PowerMinSpan later (17–18 min after the draw's end).
//   - state: unknown while the tank's input is stale (no sweep for
//     StaleAfter) or too thin (fewer than MinProbes usable probes), or
//     before its power has first been judged; else drawing while a metered
//     draw runs and for DrawingHold after it (the probes lag the meter by up
//     to 43 s); else heating or cooling, from the power with hysteresis
//     (heating from HeatingOnKW, until it falls below HeatingOffKW).
//   - a draw is the system's: both tanks supply it through the merged
//     outlet, so both are drawing.
//   - heating is judged only from a power window clear of draws (no draw
//     running or settling at any point in it). Until then the last judgement
//     holds: a reheat interrupted by a bath is heating again after it with
//     no heating_ended between, and a tank that was cooling stays cooling.
//     After a 4 L tap the right tank's bulk energy recovers at up to
//     0.8 kW (its return-fitting probe re-warming) with no heat put in, so a
//     window holding a draw can't say heating. The price: during a reheat
//     with draws every few minutes (bath-in-reheat) the window never clears,
//     and a tank whose heating wasn't yet judged is unknown between draws.
//   - source: only a tank judged heating has one, so no source is ever
//     assumed from the programmer alone (the right tank heated on CH-only
//     calls until its valve was replaced on 19 Nov, and since then CH-only
//     spells heat neither tank). HW on is hw; HW off and CH on is ch; with
//     both off, the channel that switched off within SourceHold (HW first),
//     since the coil's heat keeps reaching the probes for a while (17
//     minutes after CH_OFF on 8 Nov); else null. HW unknown is never ch.
//     A channel going unknown is a break, not a switch-off: it ends any
//     hold, so a dropped boiler sensor doesn't keep the source for
//     SourceHold.
//   - loss fit: heat loss (W/K) = loss / (T_mean − T_room), loss = −dE/dt, both from the
//     power's energy, sampled at each sweep while the tank has been cooling
//     for HeatLossQuiet, its power window is clear of draws, the room reading is
//     no older than RoomStale, and the tank is at least HeatLossMinDeltaK above
//     the room. Each sample is weighted by the hours since the previous one;
//     the fit is the weighted mean, seeded with the configured prior worth
//     PriorHours, and every weight decays by exp(−Δt/HeatLossTau) in event time.
//     The prior and old evidence decay alike, so time alone never moves the
//     fit; it only makes room for new evidence. With HeatLossTau a day, a night
//     after a step carries about 3/4 of the fit and two nights about 9/10.
//     No room reading, no fit.
//   - the loss fit's room is the boiler room, as specified. The right
//     tank's return loop sheds its heat to the house's pipework instead:
//     with the loop running its loss fits 18 W/K × (T − 14 °C), so against
//     the boiler room (23–28 °C overnight) it reads 33–39 W/K, about twice
//     PLAN.md's 15–19 W/K. That is the loop's signature, not a fault.
//     The offset's direction says why: a pumpless loop's flow rises with
//     temperature, so its loss is superlinear in T, and a line through
//     superlinear points would put the reference above the room. It comes
//     out about 10 °C below, which points to a cold sink (pipework through
//     colder parts of the house), not to the thermosiphon's curve. Two
//     cautions: the boiler room isn't an independent ambient (the tanks and
//     boiler heat it, so a fit against it partly regresses the tank on
//     itself), and over one night T and the house fall together, so the
//     14 °C intercept is an extrapolation across a narrow range, weakly
//     pinned.
//   - the right tank's P4 (upper, role return) sits on the return fitting
//     and reads the return water while the loop runs: T4 − mean(T3,T5) is
//     about −5.6 K then, against about +2.5 K with the loop stopped. Kept in
//     the energy, it lowers meanC by a few K while the loop runs, inflating
//     the loop-running heat loss by roughly 10% (power, a slope, is barely moved),
//     and steps the energy when the loop changes state. With the return
//     valve closed the right tank should read about 6 W/K against the
//     boiler room (as on the airlocked nights), with the left (3.6–4.7 W/K)
//     as the control; the difference, about 2 W/K, is the stopped loop's
//     stubs and fitting.
//   - sweeps with an unsynced clock, or no later than the tank's last, are
//     skipped. A metered draw is known only once the meter consumer decides
//     it (seconds after its first litre); sweeps before that were judged
//     without it.
package thermal

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/sweeney/common/wire/boiler"
	"github.com/sweeney/washhouse/internal/estimate"
	"github.com/sweeney/washhouse/internal/profile"
	"github.com/sweeney/washhouse/internal/tank"
)

// TankConfig is one cylinder and the prior for its loss fit.
type TankConfig struct {
	DeviceID              string
	StartingHeatLossWPerK float64 // the loss fit's starting value, W/K
}

// Config is the house's: its cylinders and where each one's loss fit
// starts.
type Config struct {
	Tanks []TankConfig
}

// tuning is how heating, drawing and the loss fit are judged. Its fields
// keep the names they had as config.
type tuning struct {
	// PowerWindow: power is the least-squares slope over this much of the
	// latest sweeps. PowerMinSpan and PowerMinSamples: with fewer samples,
	// or spanning less, the power is unknown. Sweeps come every 10–30 s
	// with probes quantised to 1/16 °C (about 0.015 kWh per probe step), so
	// a 10-minute slope is steady to about ±0.2 kW at rest, while a reheat
	// shows within minutes.
	PowerWindow     time.Duration
	PowerMinSpan    time.Duration
	PowerMinSamples int
	// PowerExclude: probe roles left out of the energy that power and the
	// loss fit use. The inlet probe sits on the cold inlet and the outlet
	// probe on the hot outlet; both answer to flow, sub-litre draws
	// included, rather than to heat in the water. With them in, a spell of
	// small draws the meter can't count shows as 1.5–2 kW "gains"; without
	// them it shows none, and real reheats are unchanged.
	PowerExclude []profile.Role
	// MinProbes: fewer usable probes (after PowerExclude) is unknown: a
	// profile needs two.
	MinProbes int
	// StaleAfter: no sweep for longer than this is unknown: four missed
	// 30 s sweeps.
	StaleAfter time.Duration
	// HeatingOnKW and HeatingOffKW: heating starts at a power of at least
	// on, and ends below off. At rest the bulk power stays within about
	// ±0.25 kW, and the weakest real reheat (one tank's share with HW and
	// CH both on) passes 0.5 kW; the gap is hysteresis.
	HeatingOnKW  float64
	HeatingOffKW float64
	// HeatingOnAfterDrawKW: inside PowerWaitAfterDraw, while the power is still
	// unknown, a tank not yet heating is judged heating if HW is on now
	// and its energy, from the sweeps after DrawingHold, rises at least this
	// fast over PowerMinSpan. A draw's settling looked like up to 0.72 kW
	// with no heat going in; reheats show 2–9 kW. 1.5 kW calls a reheat
	// about 6 min after a draw rather than 17. Cooling still waits for the
	// whole window. At least HeatingOnKW.
	HeatingOnAfterDrawKW float64
	// DrawingHold: a tank is drawing for this long after a metered draw
	// ends. The inlet probe sees a draw 1–43 s after its litres.
	DrawingHold time.Duration
	// PowerWaitAfterDraw: after a metered draw ends, the bulk probes keep falling
	// for a while. No more cold water arrives once the flow stops; what
	// they see is the inlet plume settling, and their own lag. That is not
	// heat lost, so power is unknown, and heating isn't judged, until the
	// power window starts this long after the draw's end (after a 50 L
	// shower the bulk energy kept falling for 10–12 min with no flow); at
	// least DrawingHold. Once a sweep is past it, the samples from inside it
	// are dropped, so power returns after about PowerWaitAfterDraw + PowerMinSpan.
	PowerWaitAfterDraw time.Duration
	// SourceHold: with both channels off, heating is still the source of
	// the channel that switched off up to this long ago. Heat keeps
	// reaching the probes after the programmer switches off (a tank has
	// gained for about 17 min after CH_OFF).
	SourceHold time.Duration
	// HeatLossTau: the loss fit's forgetting time constant. Evidence from a
	// night is about 7 hours; a day without evidence decays it by e, so the
	// next night carries about 3/4 of the fit, and the fit re-converges
	// within a night or two.
	HeatLossTau time.Duration
	// HeatLossQuiet: the loss fit takes evidence only after the tank has been
	// cooling this long, an hour after the last draw or reheat, while its
	// heat spreads; at least PowerWindow.
	HeatLossQuiet time.Duration
	// HeatLossMinDeltaK: no evidence from a tank less than this above the room:
	// below it, the room sensor's 1 °C steps are 20 %.
	HeatLossMinDeltaK float64
	// RoomStale: a room reading older than this is no use. statehouse
	// republishes the reading, dated by the sensor's last report, and the
	// sensor reports at least hourly.
	RoomStale time.Duration
	// PriorHours: how many hours of evidence each tank's starting loss is
	// worth: one, so a single night outweighs it.
	PriorHours float64
}

var defaultTuning = tuning{
	PowerWindow:          10 * time.Minute,
	PowerMinSpan:         5 * time.Minute,
	PowerMinSamples:      3,
	PowerExclude:         []profile.Role{profile.RoleInlet, profile.RoleOutlet},
	MinProbes:            2,
	StaleAfter:           2 * time.Minute,
	HeatingOnKW:          0.5,
	HeatingOffKW:         0.3,
	HeatingOnAfterDrawKW: 1.5,
	DrawingHold:          60 * time.Second,
	PowerWaitAfterDraw:   12 * time.Minute,
	SourceHold:           30 * time.Minute,
	HeatLossTau:          24 * time.Hour,
	HeatLossQuiet:        60 * time.Minute,
	HeatLossMinDeltaK:    5,
	RoomStale:            60 * time.Minute,
	PriorHours:           1,
}

// validate reports the problems with tu, or nil. TestDefaultTuning holds
// defaultTuning to it; tests that vary the tuning go through it too.
func (tu tuning) validate() error {
	var errs []error
	for _, d := range []struct {
		name string
		v    time.Duration
	}{
		{"power window", tu.PowerWindow}, {"power min span", tu.PowerMinSpan},
		{"stale after", tu.StaleAfter}, {"drawing hold", tu.DrawingHold}, {"power wait after draw", tu.PowerWaitAfterDraw},
		{"source hold", tu.SourceHold}, {"heat-loss tau", tu.HeatLossTau}, {"heat-loss quiet", tu.HeatLossQuiet},
		{"room stale", tu.RoomStale},
	} {
		if d.v <= 0 {
			errs = append(errs, fmt.Errorf("thermal: %s must be above 0, got %v", d.name, d.v))
		}
	}
	if tu.PowerWaitAfterDraw < tu.DrawingHold {
		errs = append(errs, fmt.Errorf("thermal: power settle %v must be at least the draw settle %v", tu.PowerWaitAfterDraw, tu.DrawingHold))
	}
	if tu.PowerMinSpan > tu.PowerWindow {
		errs = append(errs, fmt.Errorf("thermal: power min span %v must be within the power window %v", tu.PowerMinSpan, tu.PowerWindow))
	}
	if tu.HeatLossQuiet < tu.PowerWindow {
		errs = append(errs, fmt.Errorf("thermal: heat-loss quiet %v must be at least the power window %v, so a heat-loss sample's window is all quiet", tu.HeatLossQuiet, tu.PowerWindow))
	}
	if tu.PowerMinSamples < 3 {
		errs = append(errs, fmt.Errorf("thermal: power min samples must be at least 3, got %d", tu.PowerMinSamples))
	}
	if tu.MinProbes < 2 {
		errs = append(errs, fmt.Errorf("thermal: min probes must be at least 2 (a profile needs two), got %d", tu.MinProbes))
	}
	for _, r := range tu.PowerExclude {
		if !r.Valid() {
			errs = append(errs, fmt.Errorf("thermal: power exclude has unknown role %q", r))
		}
	}
	if !finite(tu.HeatingOnKW) || tu.HeatingOnKW <= 0 {
		errs = append(errs, fmt.Errorf("thermal: heating on must be finite and above 0 kW, got %v", tu.HeatingOnKW))
	}
	if !finite(tu.HeatingOnAfterDrawKW) || tu.HeatingOnAfterDrawKW < tu.HeatingOnKW {
		errs = append(errs, fmt.Errorf("thermal: heating on after a draw must be finite and at least heating on (%v kW), got %v", tu.HeatingOnKW, tu.HeatingOnAfterDrawKW))
	}
	if !finite(tu.HeatingOffKW) || tu.HeatingOffKW > tu.HeatingOnKW {
		errs = append(errs, fmt.Errorf("thermal: heating off must be finite and at most heating on (%v kW), got %v", tu.HeatingOnKW, tu.HeatingOffKW))
	}
	if !finite(tu.HeatLossMinDeltaK) || tu.HeatLossMinDeltaK <= 0 {
		errs = append(errs, fmt.Errorf("thermal: heat-loss min delta must be finite and above 0 K, got %v", tu.HeatLossMinDeltaK))
	}
	if !finite(tu.PriorHours) || tu.PriorHours <= 0 {
		errs = append(errs, fmt.Errorf("thermal: prior hours must be finite and above 0, got %v", tu.PriorHours))
	}
	return errors.Join(errs...)
}

// Tuning is the tuning by name, durations in seconds, as /api/v1/model
// shows it.
func Tuning() map[string]any {
	tu := defaultTuning
	exclude := []string{}
	for _, r := range tu.PowerExclude {
		exclude = append(exclude, string(r))
	}
	return map[string]any{
		"power_window_s": tu.PowerWindow.Seconds(), "power_min_span_s": tu.PowerMinSpan.Seconds(),
		"power_min_samples": tu.PowerMinSamples, "power_exclude": exclude, "min_probes": tu.MinProbes,
		"stale_after_s": tu.StaleAfter.Seconds(), "heating_on_kw": tu.HeatingOnKW, "heating_off_kw": tu.HeatingOffKW,
		"heating_on_after_draw_kw": tu.HeatingOnAfterDrawKW, "draw_settle_s": tu.DrawingHold.Seconds(),
		"power_settle_s": tu.PowerWaitAfterDraw.Seconds(), "source_hold_s": tu.SourceHold.Seconds(),
		"ua_tau_s": tu.HeatLossTau.Seconds(), "ua_quiet_s": tu.HeatLossQuiet.Seconds(), "ua_min_delta_k": tu.HeatLossMinDeltaK,
		"ambient_stale_s": tu.RoomStale.Seconds(), "prior_hours": tu.PriorHours,
	}
}

// settings is what a Tracker runs with: the house's config and the
// tuning.
type settings struct {
	Config
	tuning
}

// Validate reports the problems with both, or nil.
func (s settings) Validate() error { return errors.Join(s.Config.Validate(), s.validate()) }

// Validate reports the problems with c, or nil.
func (c Config) Validate() error {
	var errs []error
	if len(c.Tanks) == 0 {
		errs = append(errs, errors.New("thermal: no tanks configured"))
	}
	seen := map[string]bool{}
	for _, tc := range c.Tanks {
		if tc.DeviceID == "" {
			errs = append(errs, errors.New("thermal: a tank has no device id"))
		}
		if seen[tc.DeviceID] {
			errs = append(errs, fmt.Errorf("thermal: tank %q configured twice", tc.DeviceID))
		}
		seen[tc.DeviceID] = true
		if !finite(tc.StartingHeatLossWPerK) || tc.StartingHeatLossWPerK <= 0 {
			errs = append(errs, fmt.Errorf("thermal: tank %q starting heat loss must be finite and above 0 W/K, got %v", tc.DeviceID, tc.StartingHeatLossWPerK))
		}
	}
	return errors.Join(errs...)
}

func finite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }

// State is a tank's thermal state.
type State string

// The states.
const (
	StateUnknown State = "unknown"
	StateHeating State = "heating"
	StateDrawing State = "drawing"
	StateCooling State = "cooling"
)

// Source is what is heating a tank. SourceNone is null on the wire.
type Source string

// The sources.
const (
	SourceNone Source = ""
	SourceHW   Source = "hw"
	SourceCH   Source = "ch"
)

// EventType says what an Event reports.
type EventType string

// The event types.
const (
	EventStateChanged   EventType = "tank_state_changed"
	EventHeatingStarted EventType = "heating_started"
	EventHeatingEnded   EventType = "heating_ended"
)

// Event is one change the tracker decided, at its event time.
// tank_state_changed is sent when the state or the source changes;
// heating_started and heating_ended when the heating judgement does
// (heating held through a draw is not ended by it). Source is the new one,
// or, for heating_ended, the episode's last. PowerKW is nil when unknown.
type Event struct {
	Type     EventType
	DeviceID string
	At       time.Time
	State    State // the state after the change
	Prev     State // the state before it
	Source   Source
	PowerKW  *float64
}

// HeatLoss is a tank's loss fit.
type HeatLoss struct {
	WPerK         float64 // the fit, W/K against the boiler room
	EvidenceHours float64 // hours of evidence taken, in all (not decayed)
	PriorShare    float64 // the prior's share of the fit's weight, 0–1
}

// Status is a tank's thermal state as of its latest input.
type Status struct {
	DeviceID string
	At       time.Time // the latest sweep used; zero if none
	State    State
	// Judgement is the heating decision without the draw: heating or
	// cooling, held under drawing and its settle as it was before the
	// draw; unknown while the tank is (never judged since it was last
	// unknown, or stale). The system state is judged from it.
	Judgement State
	Source    Source   // SourceNone unless State is heating
	PowerKW   *float64 // nil when unknown
	HeatLoss  HeatLoss
}

// Tracker follows every configured tank. It is not safe for concurrent
// use: one goroutine feeds it.
type Tracker struct {
	cfg   settings
	est   *estimate.Estimator
	tanks map[string]*tankTrack
	order []string

	hw, ch channel // the programmer

	drawRunning bool      // a metered draw is running
	drawEnded   bool      // a metered draw has ended
	drawEnd     time.Time // when the last one ended

	roomOK bool // a room temperature has been read
	roomAt time.Time
	roomC  float64
}

// drawing says whether a metered draw runs at at, or ended no more than
// DrawingHold before it (the probes lag the meter).
func (t *Tracker) drawing(at time.Time) bool {
	return t.drawRunning || (t.drawEnded && at.Sub(t.drawEnd) <= t.cfg.DrawingHold)
}

// clear says whether a power window starting at from holds no drawing,
// nor the probes' catch-up after one (PowerWaitAfterDraw).
func (t *Tracker) clear(from time.Time) bool {
	return !t.drawRunning && (!t.drawEnded || from.Sub(t.drawEnd) > t.cfg.PowerWaitAfterDraw)
}

// channel is one programmer channel: its state, and when it last switched
// off from on.
type channel struct {
	sw    boiler.Switch
	wasOn bool
	offAt time.Time
}

// set takes the channel's state as of at. Only on → off is a switch-off;
// unknown is a break (the boiler sensor dropped, so it may have switched
// on, or stayed on, unseen), and ends any hold.
func (c *channel) set(at time.Time, sw boiler.Switch) {
	switch {
	case sw == boiler.Unknown:
		c.wasOn = false
	case c.sw == boiler.On && sw == boiler.Off:
		c.wasOn, c.offAt = true, at
	}
	c.sw = sw
}

// held says whether c switched off from on no more than hold before at.
func (c channel) held(at time.Time, hold time.Duration) bool {
	return c.sw != boiler.On && c.wasOn && at.Sub(c.offAt) <= hold
}

// sample is one sweep's energy, as power and the loss fit use it.
type sample struct {
	at    time.Time
	kwh   float64
	meanC float64
}

type tankTrack struct {
	cfg       TankConfig
	seen      bool
	at        time.Time // the latest sweep used
	probesOK  bool      // it had enough usable probes
	probeSet  uint64    // which probes the energy used
	samples   []sample  // within PowerWindow of at, all with sig
	power     *float64
	powerFrom time.Time // the first sample the power used

	heatingKnown    bool // heating is known (power has been judged since the tank was last unknown)
	heating         bool
	state           State
	source          Source
	lastEval        time.Time // when state was last settled
	heatingReported bool      // heating, as the last events said
	heatingSource   Source    // the heating episode's latest source

	// The loss fit: a forgetting weighted mean of loss/ΔT samples, each
	// weighted by its hours, seeded with the prior's hours.
	quietSince  time.Time // cooling since; zero when not cooling
	lastFit     time.Time // the last sample's time; zero after a break
	heatLossSum float64   // Σ w·heat loss
	wSum        float64   // Σ w, hours, decayed
	priorW      float64   // the prior's part of wSum
	heatLossAt  time.Time // when the sums were last decayed
	evidenceH   float64   // hours of evidence, not decayed
}

// New validates cfg and returns a tracker. est is the estimator for the
// energy power is computed from; it may be nil only when PowerExclude is
// empty (power is then the sweep's own estimate).
// StaleAfter is how long without a sweep before a tank is unknown.
func (t *Tracker) StaleAfter() time.Duration { return t.cfg.StaleAfter }

// HeatLossQuiet is how long a tank cools before the loss fit takes evidence.
func (t *Tracker) HeatLossQuiet() time.Duration { return t.cfg.HeatLossQuiet }

// RoomStale is the age past which a room reading is no use.
func (t *Tracker) RoomStale() time.Duration { return t.cfg.RoomStale }

func New(c Config, est *estimate.Estimator) (*Tracker, error) {
	return newWithTuning(settings{c, defaultTuning}, est)
}

func newWithTuning(cfg settings, est *estimate.Estimator) (*Tracker, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if len(cfg.PowerExclude) > 0 && est == nil {
		return nil, errors.New("thermal: power exclude needs an estimator")
	}
	t := &Tracker{cfg: cfg, est: est, tanks: map[string]*tankTrack{}}
	for _, tc := range cfg.Tanks {
		t.tanks[tc.DeviceID] = &tankTrack{cfg: tc, state: StateUnknown,
			heatLossSum: tc.StartingHeatLossWPerK * cfg.PriorHours, wSum: cfg.PriorHours, priorW: cfg.PriorHours}
		t.order = append(t.order, tc.DeviceID)
	}
	return t, nil
}

// energy is the sweep's energy and mean temperature from the probes power
// uses, with a signature of which probes those were, or ok false if fewer
// than MinProbes were usable.
func (t *Tracker) energy(sw tank.Sweep) (kwh, meanC float64, sig uint64, ok bool) {
	pp := make([]profile.Probe, 0, len(sw.Probes))
	n := 0
	for i, p := range sw.Probes {
		usable := p.TempC != nil && !p.Suspect && !slices.Contains(t.cfg.PowerExclude, p.Role)
		if usable {
			sig |= 1 << uint(i)
			n++
		}
		pp = append(pp, profile.Probe{HeightMM: p.HeightMM, TempC: p.TempC, Role: p.Role, Suspect: p.Suspect})
	}
	if n < t.cfg.MinProbes {
		return 0, 0, 0, false
	}
	if len(t.cfg.PowerExclude) == 0 {
		return sw.Estimate.KWh, sw.Estimate.MeanC, sig, true
	}
	prof, err := profile.New(pp, profile.Options{Exclude: t.cfg.PowerExclude})
	if err != nil {
		return 0, 0, 0, false
	}
	e := t.est.Assess(prof)
	return e.KWh, e.MeanC, sig, true
}

// Sweep takes a tank's sweep. A sweep with an unsynced clock, or no later
// than the tank's last, is skipped; one from a tank not configured is an
// error.
func (t *Tracker) Sweep(sw tank.Sweep) ([]Event, error) {
	tk := t.tanks[sw.DeviceID]
	if tk == nil {
		return nil, fmt.Errorf("thermal: sweep from %q, which isn't configured", sw.DeviceID)
	}
	if !sw.ClockSynced || (tk.seen && !sw.At.After(tk.at)) {
		return nil, nil
	}
	tk.seen = true
	tk.at = sw.At
	kwh, meanC, sig, ok := t.energy(sw)
	tk.probesOK = ok
	if !ok || sig != tk.probeSet {
		tk.samples = tk.samples[:0]
	}
	tk.probeSet = sig
	if ok {
		tk.samples = append(tk.samples, sample{at: sw.At, kwh: kwh, meanC: meanC})
	}
	from := sw.At.Add(-t.cfg.PowerWindow)
	if settled := t.drawEnd.Add(t.cfg.PowerWaitAfterDraw); t.drawEnded && !t.drawRunning && sw.At.After(settled) && !from.After(settled) {
		// Past the settle, its samples only hold the window back from
		// clearing: drop them, as for a probe-set change.
		from = settled.Add(time.Nanosecond)
	}
	i := 0
	for i < len(tk.samples) && tk.samples[i].at.Before(from) {
		i++
	}
	tk.samples = append(tk.samples[:0], tk.samples[i:]...)
	tk.power = nil
	if p, ok := slope(tk.samples, t.cfg.PowerMinSamples, t.cfg.PowerMinSpan); ok {
		tk.power = &p
		tk.powerFrom = tk.samples[0].at
		if t.clear(tk.powerFrom) {
			t.judge(tk)
		}
	}
	t.judgeAfterDraw(tk, sw.At)
	ev := t.evaluate(nil, tk, sw.At)
	t.fit(tk)
	return ev, nil
}

// Blind takes a sweep of tank id at at that couldn't be estimated (its
// probes unreadable): the tank knows nothing from then, so its state is
// unknown at once, not only once its last good sweep goes stale, and a
// heating spell ends (sweeney/washhouse#17: a dead bus left the right tank
// "heating" for 9 minutes). Skipped as Sweep skips: unsynced, or no later
// than the tank's last.
func (t *Tracker) Blind(id string, at time.Time, clockSynced bool) ([]Event, error) {
	tk := t.tanks[id]
	if tk == nil {
		return nil, fmt.Errorf("thermal: sweep from %q, which isn't configured", id)
	}
	if !clockSynced || (tk.seen && !at.After(tk.at)) {
		return nil, nil
	}
	tk.seen, tk.at, tk.probesOK = true, at, false
	tk.samples = tk.samples[:0]
	tk.power = nil
	return t.evaluate(nil, tk, at), nil
}

// fit adds the latest sweep to tk's loss fit if it is evidence: the tank
// cooling, quiet for HeatLossQuiet, its power window clear of draws, the room
// temperature fresh, and the tank at least HeatLossMinDeltaK above it. The sample
// is loss/ΔT with loss = −dE/dt, weighted by the hours since the previous
// sample.
func (t *Tracker) fit(tk *tankTrack) {
	at := tk.at
	n := len(tk.samples)
	ok := tk.state == StateCooling && !tk.quietSince.IsZero() && at.Sub(tk.quietSince) >= t.cfg.HeatLossQuiet &&
		tk.power != nil && t.clear(tk.powerFrom) && n > 0 &&
		t.roomOK && math.Abs(at.Sub(t.roomAt).Hours()) <= t.cfg.RoomStale.Hours()
	var dT float64
	if ok {
		dT = tk.samples[n-1].meanC - t.roomC
		ok = dT >= t.cfg.HeatLossMinDeltaK
	}
	if !ok {
		tk.lastFit = time.Time{}
		return
	}
	prev := tk.lastFit
	tk.lastFit = at
	if prev.IsZero() || at.Sub(prev) > t.cfg.StaleAfter {
		return
	}
	h := at.Sub(prev).Hours()
	t.decay(tk, at)
	heatLoss := -*tk.power * 1000 / dT
	tk.heatLossSum += h * heatLoss
	tk.wSum += h
	tk.evidenceH += h
}

// decay forgets tk's fit by exp(−Δt/HeatLossTau) since it was last decayed. Old
// evidence and the prior decay alike, so time alone never moves the fit;
// it only makes room for new evidence.
func (t *Tracker) decay(tk *tankTrack, at time.Time) {
	if !tk.heatLossAt.IsZero() && at.After(tk.heatLossAt) {
		f := math.Exp(-at.Sub(tk.heatLossAt).Hours() / t.cfg.HeatLossTau.Hours())
		tk.heatLossSum *= f
		tk.wSum *= f
		tk.priorW *= f
	}
	if tk.heatLossAt.IsZero() || at.After(tk.heatLossAt) {
		tk.heatLossAt = at
	}
}

// judgeAfterDraw judges a tank heating, after a draw and until its power is
// judged again, from the sweeps since DrawingHold after it, if HW is on now
// and they rise at HeatingOnAfterDrawKW or more (Config). HW, on now: the
// coil's afterglow after HW switches off reached 1.5 kW, with CH on too, and
// CH heats neither tank since the right's valve was replaced (tanktemp's
// reviews of #15); a CH-only rise waits for the power.
func (t *Tracker) judgeAfterDraw(tk *tankTrack, at time.Time) {
	if !t.drawEnded || t.drawRunning || (tk.power != nil && t.clear(tk.powerFrom)) || t.hw.sw != boiler.On {
		return // not after a draw, or the power is judged again already
	}
	from := t.drawEnd.Add(t.cfg.DrawingHold)
	var ss []sample
	for _, s := range tk.samples {
		if s.at.After(from) {
			ss = append(ss, s)
		}
	}
	if p, ok := slope(ss, t.cfg.PowerMinSamples, t.cfg.PowerMinSpan); ok && p >= t.cfg.HeatingOnAfterDrawKW {
		tk.heating, tk.heatingKnown = true, true
	}
}

// judge decides heating from the power, with hysteresis: heating starts at
// HeatingOnKW and ends below HeatingOffKW.
func (t *Tracker) judge(tk *tankTrack) {
	p := *tk.power
	if tk.heating {
		tk.heating = p >= t.cfg.HeatingOffKW
	} else {
		tk.heating = p >= t.cfg.HeatingOnKW
	}
	tk.heatingKnown = true
}

// stale says whether tk's input is too old or too thin to know anything.
func (t *Tracker) stale(tk *tankTrack, at time.Time) bool {
	return !tk.seen || !tk.probesOK || at.Sub(tk.at) > t.cfg.StaleAfter
}

// evaluate settles tk's state at at and appends the events its change
// makes.
func (t *Tracker) evaluate(ev []Event, tk *tankTrack, at time.Time) []Event {
	wasHeating, prev, prevSource := tk.heatingReported, tk.state, tk.source
	state, source := StateUnknown, SourceNone
	switch {
	case t.stale(tk, at):
		tk.heatingKnown, tk.heating = false, false
	case t.drawing(at):
		// The heating decision holds through a draw: its loss swamps the
		// power, and is judged again once the window is clear of it.
		state = StateDrawing
	case !tk.heatingKnown:
	case tk.heating:
		state, source = StateHeating, t.source(at)
	default:
		state = StateCooling
	}
	tk.state, tk.source, tk.lastEval, tk.heatingReported = state, source, at, tk.heating
	if state == StateHeating {
		tk.heatingSource = source
	}
	switch {
	case state != StateCooling:
		tk.quietSince = time.Time{}
	case prev != StateCooling:
		tk.quietSince = at
	}
	power := t.powerAt(tk, at)
	if state != prev || source != prevSource {
		ev = append(ev, Event{Type: EventStateChanged, DeviceID: tk.cfg.DeviceID, At: at, State: state, Prev: prev, Source: source, PowerKW: power})
	}
	switch {
	case tk.heating && !wasHeating:
		ev = append(ev, Event{Type: EventHeatingStarted, DeviceID: tk.cfg.DeviceID, At: at, State: state, Prev: prev, Source: source, PowerKW: power})
	case !tk.heating && wasHeating:
		ev = append(ev, Event{Type: EventHeatingEnded, DeviceID: tk.cfg.DeviceID, At: at, State: state, Prev: prev, Source: tk.heatingSource, PowerKW: power})
		tk.heatingSource = SourceNone
	}
	return ev
}

// source is what heats a tank that is gaining heat at at: HW if HW is on,
// else CH if CH is on and HW off; with both off, the channel that was on
// within SourceHold (HW first), since the coil's heat keeps reaching the
// probes after the call ends; else none. Which tank the heat goes to is
// never assumed: only a tank gaining heat has a source.
func (t *Tracker) source(at time.Time) Source {
	hold := t.cfg.SourceHold
	switch {
	case t.hw.sw == boiler.On:
		return SourceHW
	case t.hw.sw == boiler.Off && t.ch.sw == boiler.On:
		return SourceCH
	case t.hw.held(at, hold):
		return SourceHW
	case t.hw.sw == boiler.Off && t.ch.held(at, hold):
		return SourceCH
	}
	return SourceNone
}

// powerAt is tk's power as known at at: unknown once the tank is stale.
func (t *Tracker) powerAt(tk *tankTrack, at time.Time) *float64 {
	if tk.power == nil || t.stale(tk, at) || !t.clear(tk.powerFrom) {
		return nil // a window holding a draw or its catch-up measures the draw
	}
	p := *tk.power
	return &p
}

// slope is the least-squares slope of energy against time, in kW, or ok
// false with fewer than minN samples or a span under minSpan.
func slope(ss []sample, minN int, minSpan time.Duration) (float64, bool) {
	if len(ss) < minN || ss[len(ss)-1].at.Sub(ss[0].at) < minSpan {
		return 0, false
	}
	var n, sx, sy, sxx, sxy float64
	for _, s := range ss {
		x := s.at.Sub(ss[0].at).Hours()
		n++
		sx += x
		sy += s.kwh
		sxx += x * x
		sxy += x * s.kwh
	}
	d := n*sxx - sx*sx
	if d == 0 {
		return 0, false
	}
	return (n*sxy - sx*sy) / d, true
}

// Programmer takes the programmer's HW and CH state as of at (from a switch
// event or a heartbeat; Unknown when not known).
func (t *Tracker) Programmer(at time.Time, hw, ch boiler.Switch) []Event {
	t.hw.set(at, hw)
	t.ch.set(at, ch)
	return t.evaluateAll(at)
}

// evaluateAll settles every tank seen so far at at.
func (t *Tracker) evaluateAll(at time.Time) []Event {
	var ev []Event
	for _, id := range t.order {
		tk := t.tanks[id]
		if tk.seen {
			ev = t.evaluate(ev, tk, at)
		}
	}
	return ev
}

// RoomTemperature takes a boiler-room temperature reading. A reading that isn't
// finite is ignored.
func (t *Tracker) RoomTemperature(at time.Time, tempC float64) {
	if !finite(tempC) || (t.roomOK && at.Before(t.roomAt)) {
		return
	}
	t.roomOK, t.roomAt, t.roomC = true, at, tempC
}

// MeteredDraw says a metered draw started (running true) or ended at at:
// the meter consumer's draw_started and draw_ended. The draw is the
// system's: both tanks supply it through the merged outlet.
func (t *Tracker) MeteredDraw(at time.Time, running bool) []Event {
	if running {
		t.drawRunning = true
	} else if t.drawRunning {
		t.drawRunning, t.drawEnded, t.drawEnd = false, true, at
	}
	return t.evaluateAll(at)
}

// Tick advances event time to at without an input, so a tank can go stale.
func (t *Tracker) Tick(at time.Time) []Event { return t.evaluateAll(at) }

// ExpireStale settles, at at, each tank that stale judges stale or blind
// by then (its last sweep older than StaleAfter, or refused for too few
// probes), as Tick would, and leaves every other tank to its next sweep or
// Tick. The engine calls it at every input, so a tank goes unknown at
// whichever input crosses StaleAfter, not only at a sweep or a Tick
// (sweeney/washhouse#35), and no fresh tank's state moves on an input that
// isn't its own. A tank never swept is skipped, as in evaluateAll: it is
// unknown already, and there is nothing to settle.
func (t *Tracker) ExpireStale(at time.Time) []Event {
	var ev []Event
	for _, id := range t.order {
		if tk := t.tanks[id]; tk.seen && t.stale(tk, at) {
			ev = t.evaluate(ev, tk, at)
		}
	}
	return ev
}

// judgement is tk's heating decision as of its last evaluation.
func judgement(tk *tankTrack) State {
	switch {
	case !tk.heatingKnown:
		return StateUnknown
	case tk.heating:
		return StateHeating
	}
	return StateCooling
}

// Tank returns a tank's status, or ok false if it isn't configured.
func (t *Tracker) Tank(id string) (Status, bool) {
	tk := t.tanks[id]
	if tk == nil {
		return Status{}, false
	}
	return Status{DeviceID: id, At: tk.at, State: tk.state, Judgement: judgement(tk), Source: tk.source, PowerKW: t.powerAt(tk, tk.lastEval),
		HeatLoss: HeatLoss{WPerK: tk.heatLossSum / tk.wSum, EvidenceHours: tk.evidenceH, PriorShare: tk.priorW / tk.wSum}}, true
}
