package engine

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/sweeney/common/wire/boiler"
	"github.com/sweeney/common/wire/tanktemp"
	"github.com/sweeney/washhouse/internal/cylinder"
	"github.com/sweeney/washhouse/internal/draw"
	"github.com/sweeney/washhouse/internal/estimate"
	"github.com/sweeney/washhouse/internal/meter"
	"github.com/sweeney/washhouse/internal/tank"
	"github.com/sweeney/washhouse/internal/thermal"
)

// Engine holds the system's in-memory state. It is not safe for concurrent
// use.
type Engine struct {
	cfg settings
	now time.Time // event time: the latest any input carried
	// started is tanktemp's first dated input's time (a sweep or a meter
	// message): the programmer's silence, a never-heard tank's grace and a
	// draw's rest are judged from no earlier. Neither the programmer nor
	// the room starts it: their retained messages are dated by their last
	// report, which can be half an hour old at a start (sweeney/washhouse#19).
	started time.Time
	tanks   map[string]*tankRecord
	order   []string
	meter   *meter.Consumer
	thermal *thermal.Tracker
	attr    *draw.Attributor
	est     *estimate.Estimator

	// The trackers, each its own type (its file says what it judges).
	prog   programmer
	room   room
	low    lowLatch
	sys    systemJudge
	recent recentDraws
	outlet outletLearner
	sweep  sweepGroup

	held []meter.Draw // ended by the meter, draw_ended not yet given

	// The meter's latest taken message, for State's meter part.
	meterSeen     bool
	meterAt       time.Time
	meterCount    uint64
	countingSince time.Time

	tanktemp TanktempStatus // tanktemp's latest status
}

// tankRecord is one cylinder's model and its latest sweep.
type tankRecord struct {
	model *tank.Tank
	seen  bool           // a sweep was taken
	last  tank.Sweep     // the latest sweep taken
	ok    bool           // the latest sweep was estimated
	errs  map[string]int // tanktemp's error codes in the latest sweep, counted

	spell faultSpell // its blind spell (updateFaults)
}

// New validates cfg and returns an engine with nothing known.
func New(c Config) (*Engine, error) { return newWithTuning(settings{c, defaultTuning}) }

// RecentDraws is how many ended draws Recent keeps.
func (e *Engine) RecentDraws() int { return e.cfg.RecentDraws }

func newWithTuning(cfg settings) (*Engine, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	v, err := cylinder.New(cfg.Cylinder)
	if err != nil {
		return nil, err
	}
	est, err := estimate.New(v, cfg.Estimate)
	if err != nil {
		return nil, err
	}
	e := &Engine{cfg: cfg, tanks: map[string]*tankRecord{}, est: est, sys: newSystemJudge(cfg.ColdOnK, cfg.ColdMarginK),
		prog: newProgrammer(cfg.BoilerHeartbeat, cfg.BoilerMissedHeartbeats), room: newRoom(cfg.ColdRoomTau),
		recent: newRecentDraws(cfg.RecentDraws), low: newLowLatch(cfg.LowHotWaterL, cfg.LowHotWaterMarginL)}
	for _, tc := range cfg.Tanks {
		m, err := tank.New(tc.Config, est)
		if err != nil {
			return nil, err
		}
		e.tanks[tc.DeviceID] = &tankRecord{model: m}
		e.order = append(e.order, tc.DeviceID)
	}
	if e.meter, err = meter.New(cfg.Meter); err != nil {
		return nil, err
	}
	if e.thermal, err = thermal.New(cfg.thermalConfig(), est); err != nil {
		return nil, err
	}
	for _, id := range e.order {
		e.tanks[id].model.SetRamp(e.thermal.HeatLossQuiet())
	}
	e.sweep = newSweepGroup(e.thermal.StaleAfter())
	e.outlet = newOutletLearner(e.thermal.HeatLossQuiet())
	if e.attr, err = draw.New(cfg.drawConfig()); err != nil {
		return nil, err
	}
	return e, nil
}

// startAndAdvanceTo moves event time forward to t, starting the clock
// (started) at the first tanktemp input.
func (e *Engine) startAndAdvanceTo(t time.Time) {
	if e.started.IsZero() {
		e.started = t
	}
	e.advanceTo(t)
}

// advanceTo moves event time on without starting the silence grace: a
// programmer input's own time is old when it is a retained replay.
func (e *Engine) advanceTo(t time.Time) {
	if t.After(e.now) {
		e.now = t
	}
}

// sorted orders ev by event time, keeping the order of equal times.
func sorted(ev []Event) []Event {
	sort.SliceStable(ev, func(i, j int) bool { return ev[i].At.Before(ev[j].At) })
	return ev
}

// ErrBlindSweep wraps TankState's error for a sweep the tank's model
// refused (too few usable probes): the tank is blind, which its fault and
// tank_lost report, so a caller needn't treat each such sweep as a fault of
// its own.
var ErrBlindSweep = errors.New("engine: blind sweep")

// TankState takes a tanktemp sweep. A sweep with an unsynced clock, or no
// later than that tank's last, is skipped. A sweep from a tank not
// configured, or one the tank's model refuses (fewer than two usable
// probes, say), is an error; the latter leaves the tank's estimate
// unknown.
func (e *Engine) TankState(st tanktemp.State) ([]Event, error) {
	slot := e.tanks[st.DeviceID]
	if slot == nil {
		return nil, fmt.Errorf("engine: state from %q, which isn't configured", st.DeviceID)
	}
	if !st.ClockSynced || (slot.seen && !st.Timestamp.After(slot.last.At)) {
		return e.finishInput(nil), nil
	}
	e.startAndAdvanceTo(st.Timestamp)
	// A draw that ended before this sweep is known before it is judged.
	ev := e.meterEvents(nil, e.meter.Tick(st.Timestamp))
	sw, err := slot.model.Sweep(st)
	slot.seen = true
	slot.errs = errorsOf(st)
	e.sweep.in(st.Timestamp) // a refused state still counts for its sweep
	if err != nil {
		slot.ok = false
		slot.last = tank.Sweep{DeviceID: st.DeviceID, At: st.Timestamp, ClockSynced: st.ClockSynced,
			ProbesTotal: len(st.Sensors), ProbesOK: usable(st, e.trust(st.DeviceID))}
		// The tank knows nothing from this sweep: its state is unknown now.
		tev, _ := e.thermal.Blind(st.DeviceID, st.Timestamp, st.ClockSynced)
		return e.finishInput(e.thermalEvents(ev, tev)), fmt.Errorf("%w: %w", ErrBlindSweep, err)
	}
	slot.ok, slot.last = true, sw
	tev, err := e.thermal.Sweep(sw)
	if err != nil {
		return e.finishInput(ev), err // can't happen: the tanks are the same, by Validate
	}
	ev = e.thermalEvents(ev, tev)
	ev = e.attributions(ev, e.attr.Sweep(sw))
	return e.finishInput(ev), nil
}

// finishInput finishes an input: a tank whose sweeps have gone stale, the
// programmer's silence, the tanks' faults, low_hot_water and the system
// state are judged at the new event time, and the events are sorted. A
// stale tank is settled as unknown whichever input moved event time past
// its last sweep, so it is never blind and still cooling or heating
// (sweeney/washhouse#35). That comes before the system is judged: sorted
// is stable, so the tanks' changes come out before the system's, as at a
// Tick.
func (e *Engine) finishInput(ev []Event) []Event {
	ev = e.thermalEvents(ev, e.thermal.ExpireStale(e.now))
	ev = e.boilerSilence(ev)
	ev = e.updateFaults(ev)
	e.updateLowHotWater()
	ev = e.updateSystemState(ev)
	return sorted(ev)
}

func (e *Engine) trust(id string) bool {
	if slot, ok := e.tanks[id]; ok {
		return slot.model.TrustsSuspect()
	}
	return false
}

// Meter takes a tanktemp meter message.
func (e *Engine) Meter(m tanktemp.Meter) []Event {
	ev := e.meter.Feed(m)
	if h := e.meter.Health(); m.DeviceID == e.cfg.Meter.DeviceID && h.Run.Seq == m.Seq && h.Run.CountingSince.Equal(m.CountingSince) {
		// taken: the consumer's latest message is this one, not one it
		// refused, or a duplicate of an earlier one
		e.meterSeen, e.meterCount, e.countingSince = true, m.Count, m.CountingSince
		if m.ClockSynced {
			e.meterAt = m.Timestamp // an unsynced time can't be trusted
			e.startAndAdvanceTo(m.Timestamp)
		}
		e.sweep.end()
		if m.Trigger == tanktemp.TriggerSweep && m.ClockSynced {
			e.sweep.in(m.Timestamp)
		}
	}
	out := e.meterEvents(nil, ev)
	return e.finishInput(e.attributions(out, e.attr.Tick(e.now)))
}

// Status takes a tanktemp status message. The last will says only that
// tanktemp is offline. A status with a timestamp moves event time on, and
// is then taken as time passing (Tick): what comes due by it (a draw's
// end, a tank going stale, a tank's loss or restore, the programmer's
// silence, the system state) is returned, the tanks' before the
// system's (sweeney/washhouse#33; tanktemp's review of #36). The last
// will moves no time.
func (e *Engine) Status(s tanktemp.Status) []Event {
	e.sweep.end() // no sweep's: it ends any hold
	on := s.Online
	st := TanktempStatus{Online: &on}
	if s.Timestamp != nil {
		at := *s.Timestamp
		st.At = &at
		v := s.Version
		st.Version = &v
		e.advanceTo(at) // a retained status can be old, as a programmer input
	}
	e.tanktemp = st
	return e.Tick(e.now)
}

// BoilerEvent takes a programmer switch event. It applies unless it is
// older than the last programmer input applied.
func (e *Engine) BoilerEvent(b boiler.Event) []Event {
	e.sweep.end()
	return e.finishInput(e.programmer(b.Timestamp, b.HW, b.CH))
}

// BoilerSystem takes a boiler-sensor system message. A HEARTBEAT with
// ready true says what HW and CH are (boiler.System.ReadyHeartbeat), and
// sets the heartbeat interval if it carries one. A SHUTDOWN (the last
// will, or a clean shutdown) makes both unknown. Either applies only if it
// is no older than the last programmer input applied: a last will is dated
// when boiler-sensor connected, so a retained one from before the latest
// heartbeat changes nothing. Anything else (RECONNECTED, STARTUP, a
// heartbeat before the GPIO baseline) changes nothing.
func (e *Engine) BoilerSystem(s boiler.System) []Event {
	e.sweep.end()
	switch {
	case s.ReadyHeartbeat():
		if s.HeartbeatMS != nil && *s.HeartbeatMS > 0 {
			e.prog.setInterval(s.Timestamp, time.Duration(*s.HeartbeatMS)*time.Millisecond)
		}
		return e.finishInput(e.programmer(s.Timestamp, s.HW, s.CH))
	case s.Event == boiler.SystemShutdown:
		return e.finishInput(e.programmer(s.Timestamp, boiler.Unknown, boiler.Unknown))
	}
	return e.finishInput(nil)
}

func (e *Engine) programmer(at time.Time, hw, ch boiler.Switch) []Event {
	if !e.prog.apply(at, hw, ch) {
		return nil
	}
	e.advanceTo(at)
	return e.switched(at)
}

// switched passes the programmer's switches, as of at, on.
func (e *Engine) switched(at time.Time) []Event {
	e.attr.HW(at, e.prog.hw)
	return e.thermalEvents(nil, e.thermal.Programmer(at, e.prog.hw, e.prog.ch))
}

// boilerSilence makes HW and CH unknown once the programmer has been silent
// for BoilerMissedHeartbeats intervals (programmer.silence).
func (e *Engine) boilerSilence(out []Event) []Event {
	if at, ok := e.prog.silence(e.now, e.started); ok {
		out = append(out, e.switched(at)...)
	}
	return out
}

// RoomTemperature takes a boiler-room temperature read at at. One older than the
// latest is ignored. It moves event time on but doesn't start the clock
// (started): statehouse's retained reading is dated by the sensor's last
// report (tanktemp's review of #21).
func (e *Engine) RoomTemperature(at time.Time, tempC float64) []Event {
	if !e.room.take(at, tempC) {
		return e.finishInput(nil)
	}
	e.advanceTo(at)
	e.thermal.RoomTemperature(at, tempC)
	return e.finishInput(nil)
}

// SmoothedRoom is the smoothed room cold is judged against, ok false before the
// first reading since the engine started.
func (e *Engine) SmoothedRoom() (float64, bool) { return e.room.smoothed() }

// Tick moves event time to t (never back) with no input, and returns what
// that ends: draws, continuous flows, attributions waiting on sweeps, a
// tank going stale.
func (e *Engine) Tick(t time.Time) []Event {
	e.advanceTo(t) // time passing isn't an input: it doesn't start the grace
	ev := e.meterEvents(nil, e.meter.Tick(e.now))
	ev = e.attributions(ev, e.attr.Tick(e.now))
	ev = e.thermalEvents(ev, e.thermal.Tick(e.now))
	return e.finishInput(ev)
}

// DrawsDoneAfter is how long after the last input a Tick must come for every draw
// to have ended and been attributed: the meter's DrawEnd, then the
// attribution's longest wait.
func (e *Engine) DrawsDoneAfter() time.Duration {
	return e.meter.DrawEnd() + e.attr.DrawsDoneAfter() + time.Second
}

// Pending says whether a draw is running or waiting for its attribution.
func (e *Engine) Pending() bool {
	_, running := e.meter.Draw()
	return running || len(e.held) > 0 || e.attr.Pending() > 0
}
