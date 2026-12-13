package engine

import (
	"slices"
	"testing"
	"time"

	"github.com/sweeney/common/wire/boiler"
	"github.com/sweeney/common/wire/tanktemp"
	"github.com/sweeney/washhouse/internal/draw"
)

// The programmer applies inputs in time order: an older one changes
// nothing, an equal or later one sets both switches.
func TestProgrammerOrder(t *testing.T) {
	t0 := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	p := newProgrammer(time.Minute, 2.5)
	if !p.apply(t0, boiler.On, boiler.Off) || p.hw != boiler.On || p.ch != boiler.Off {
		t.Fatalf("first: %+v", p)
	}
	if p.apply(t0.Add(-time.Second), boiler.Off, boiler.On) || p.hw != boiler.On {
		t.Errorf("older applied: %+v", p)
	}
	if !p.apply(t0, boiler.Off, boiler.On) || p.hw != boiler.Off || p.ch != boiler.On {
		t.Errorf("equal: %+v", p)
	}
}

// A heartbeat's interval applies unless the heartbeat is older.
func TestProgrammerInterval(t *testing.T) {
	t0 := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	p := newProgrammer(time.Minute, 2.5)
	p.apply(t0, boiler.On, boiler.On)
	p.setInterval(t0.Add(-time.Second), 5*time.Minute)
	if p.interval != time.Minute {
		t.Errorf("older heartbeat set the interval: %v", p.interval)
	}
	p.setInterval(t0, 5*time.Minute)
	if p.interval != 5*time.Minute {
		t.Errorf("interval %v", p.interval)
	}
}

// Silence: unknown once now is more than missed intervals past the later
// of the last input and the clock's start, dated at that limit, once; not
// before tanktemp starts the clock, nor before any input; and nothing to
// change when both are unknown already.
func TestProgrammerSilence(t *testing.T) {
	t0 := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	p := newProgrammer(time.Minute, 2.5)
	if _, ok := p.silence(t0.Add(time.Hour), t0); ok {
		t.Error("silent before any input")
	}
	p.apply(t0, boiler.On, boiler.Off)
	if _, ok := p.silence(t0.Add(time.Hour), time.Time{}); ok {
		t.Error("silent before the clock started")
	}
	started := t0.Add(time.Minute)
	if _, ok := p.silence(started.Add(150*time.Second), started); ok {
		t.Error("silent at the limit")
	}
	at, ok := p.silence(started.Add(151*time.Second), started)
	if !ok || !at.Equal(started.Add(150*time.Second)) {
		t.Errorf("silence %v %v, want at the limit from the clock's start", at, ok)
	}
	if _, ok := p.silence(started.Add(time.Hour), started); ok {
		t.Error("silent twice")
	}
	p.apply(t0.Add(time.Hour), boiler.Unknown, boiler.Unknown)
	if _, ok := p.silence(t0.Add(2*time.Hour), started); ok {
		t.Error("silence changed switches already unknown")
	}
}

// The programmer's HW and CH are unknown until an event or a ready
// heartbeat says; a RECONNECTED, a last will, a STARTUP or a heartbeat not
// yet ready changes nothing.
func TestBoilerTriState(t *testing.T) {
	e := newEngine(t, planConfig())
	check := func(step, hw, ch string) {
		t.Helper()
		b := e.State().Boiler
		if boolStr(b.HW) != hw || boolStr(b.CH) != ch {
			t.Fatalf("%s: hw %s ch %s, want hw %s ch %s", step, boolStr(b.HW), boolStr(b.CH), hw, ch)
		}
	}
	check("start", "nil", "nil")
	at := t0
	next := func() time.Time { at = at.Add(time.Minute); return at }

	e.BoilerSystem(boiler.System{Shape: boiler.ShapeSystem, Event: boiler.SystemReconnected, Timestamp: next()})
	check("RECONNECTED first", "nil", "nil")
	e.BoilerSystem(boiler.System{Shape: boiler.ShapeStatus, Event: boiler.SystemHeartbeat, Timestamp: next(),
		HW: boiler.On, CH: boiler.On, Ready: bp(false)})
	check("heartbeat not ready", "nil", "nil")
	e.BoilerSystem(boiler.System{Shape: boiler.ShapeStatus, Event: boiler.SystemHeartbeat, Timestamp: next(),
		HW: boiler.On, CH: boiler.On})
	check("heartbeat with no ready", "nil", "nil")
	e.BoilerSystem(boiler.System{Shape: boiler.ShapeStatus, Event: boiler.SystemStartup, Timestamp: next(),
		HW: boiler.On, CH: boiler.On, Ready: bp(true)})
	check("STARTUP", "nil", "nil")
	e.BoilerSystem(boiler.System{Shape: boiler.ShapeStatus, Event: boiler.SystemHeartbeat, Timestamp: next(),
		HW: boiler.On, CH: boiler.Off, Ready: bp(true)})
	check("ready heartbeat", "on", "off")
	e.BoilerSystem(boiler.System{Shape: boiler.ShapeSystem, Event: boiler.SystemReconnected, Timestamp: next()})
	check("RECONNECTED after", "on", "off")
	e.BoilerSystem(boiler.System{Shape: boiler.ShapeSystem, Event: boiler.SystemShutdown, Reason: "MQTT_DISCONNECT",
		Source: "last_will", Timestamp: t0.Add(-19 * 24 * time.Hour)})
	check("last will", "on", "off")
	e.BoilerEvent(boiler.Event{Timestamp: next(), Event: boiler.EventCHOn, HW: boiler.On, CH: boiler.On})
	check("CH_ON", "on", "on")
	e.BoilerEvent(boiler.Event{Timestamp: next(), Event: boiler.EventHWOff, HW: boiler.Off, CH: boiler.On})
	check("HW_OFF", "off", "on")
	e.BoilerSystem(boiler.System{Shape: boiler.ShapeStatus, Event: boiler.SystemHeartbeat, Timestamp: next(),
		HW: boiler.Unknown, CH: boiler.Off, Ready: bp(true)})
	check("heartbeat with HW unknown", "nil", "off")
	if got := e.State().At; !got.Equal(at) {
		t.Errorf("state at %v, want %v (the last-will's old timestamp must not move time back)", got, at)
	}
}

// A last will dated after the last applied programmer input makes HW and
// CH unknown; one dated before it (a retained will from the last connect)
// is ignored. A heartbeat after the will makes them known again.
func TestBoilerLastWill(t *testing.T) {
	e := newEngine(t, planConfig())
	e.BoilerSystem(hb(t0, boiler.On, boiler.Off))
	e.BoilerSystem(lastWill(t0.Add(-time.Minute)))
	if b := e.State().Boiler; boolStr(b.HW) != "on" || boolStr(b.CH) != "off" {
		t.Fatalf("an older will changed hw %s ch %s", boolStr(b.HW), boolStr(b.CH))
	}
	e.BoilerSystem(lastWill(t0.Add(time.Minute)))
	if b := e.State().Boiler; b.HW != nil || b.CH != nil {
		t.Fatalf("after a newer will: hw %s ch %s, want unknown", boolStr(b.HW), boolStr(b.CH))
	}
	e.BoilerSystem(hb(t0.Add(30*time.Second), boiler.On, boiler.On))
	if b := e.State().Boiler; b.HW != nil {
		t.Errorf("a heartbeat older than the will applied: hw %s", boolStr(b.HW))
	}
	e.BoilerSystem(hb(t0.Add(2*time.Minute), boiler.Off, boiler.On))
	if b := e.State().Boiler; boolStr(b.HW) != "off" || boolStr(b.CH) != "on" {
		t.Errorf("after the next heartbeat: hw %s ch %s, want off on", boolStr(b.HW), boolStr(b.CH))
	}
}

// More than BoilerMissedHeartbeats × the heartbeat interval of event time
// without a heartbeat or event makes HW and CH unknown, judged on Tick and
// on any input. The interval is the heartbeat's own heartbeat_ms when it
// carries one, else BoilerHeartbeat.
func TestBoilerSilence(t *testing.T) {
	cfg := planConfig()
	limit := time.Duration(float64(cfg.BoilerHeartbeat) * cfg.BoilerMissedHeartbeats)
	// (tanktemp's first input starts the clock: silence isn't judged before)
	listening := func(e *Engine) { e.TankState(uniform(left, t0, 50)) }
	e := newEngine(t, cfg)
	listening(e)
	e.BoilerSystem(hb(t0, boiler.On, boiler.Off))
	e.Tick(t0.Add(limit))
	if b := e.State().Boiler; boolStr(b.HW) != "on" {
		t.Fatalf("at exactly the limit: hw %s, want still on", boolStr(b.HW))
	}
	e.Tick(t0.Add(limit + time.Second))
	if b := e.State().Boiler; b.HW != nil || b.CH != nil {
		t.Fatalf("past the limit: hw %s ch %s, want unknown", boolStr(b.HW), boolStr(b.CH))
	}
	// on an input, not only on Tick
	e = newEngine(t, cfg)
	listening(e) // see TestBoilerSilenceGraceAtStartup
	e.BoilerSystem(hb(t0, boiler.On, boiler.Off))
	e.RoomTemperature(t0.Add(limit+time.Second), 20)
	if b := e.State().Boiler; b.HW != nil {
		t.Errorf("past the limit on an input: hw %s, want unknown", boolStr(b.HW))
	}
	// an event resets the clock as a heartbeat does
	e = newEngine(t, cfg)
	listening(e)
	e.BoilerSystem(hb(t0, boiler.On, boiler.Off))
	e.BoilerEvent(boiler.Event{Timestamp: t0.Add(limit / 2), Event: boiler.EventCHOn, HW: boiler.On, CH: boiler.On})
	e.Tick(t0.Add(limit + time.Second))
	if b := e.State().Boiler; boolStr(b.HW) != "on" || boolStr(b.CH) != "on" {
		t.Errorf("an event inside the limit: hw %s ch %s, want on on", boolStr(b.HW), boolStr(b.CH))
	}
	// the heartbeat's own interval
	e = newEngine(t, cfg)
	listening(e)
	h := hb(t0, boiler.On, boiler.Off)
	ms := int64(time.Minute / time.Millisecond)
	h.HeartbeatMS = &ms
	e.BoilerSystem(h)
	e.Tick(t0.Add(time.Duration(float64(time.Minute)*cfg.BoilerMissedHeartbeats) + time.Second))
	if b := e.State().Boiler; b.HW != nil {
		t.Errorf("past 2.5 × the heartbeat's 1 min: hw %s, want unknown", boolStr(b.HW))
	}
}

// The HW going unknown on silence reaches the draw attribution: a draw
// inside it is hw_unknown, so its shares are unknown.
func TestBoilerSilenceReachesDraws(t *testing.T) {
	cfg := planConfig()
	e := newEngine(t, cfg)
	e.BoilerSystem(hb(t0, boiler.Off, boiler.Off))
	m := &meterSim{since: t0.Add(-time.Hour)}
	e.Meter(m.msg(t0, tanktemp.TriggerSweep, tanktemp.LevelOpen))
	start := t0.Add(time.Hour)
	var ev []Event
	fed := false
	for at := start.Add(-time.Minute); at.Before(start.Add(15 * time.Minute)); at = at.Add(30 * time.Second) {
		if !fed && at.After(start) {
			ev = append(ev, m.draw(e, start, 5, 10*time.Second)...)
			fed = true
		}
		for _, id := range []string{left, right} {
			x, err := e.TankState(uniform(id, at, 55))
			if err != nil {
				t.Fatal(err)
			}
			ev = append(ev, x...)
		}
	}
	ev = append(ev, e.Tick(start.Add(time.Hour))...)
	b := ofType(ev, EventDrawBalanced)
	if len(b) != 1 || !slices.Contains(b[0].Balanced.Reasons, draw.ReasonHWUnknown) {
		t.Fatalf("draw_balanced %+v, want one with hw_unknown", b)
	}
}

// A programmer input older than the last applied one is ignored: a
// retained message delivered on a reconnect after a newer heartbeat can't
// roll HW and CH back.
func TestBoilerOlderInputIgnored(t *testing.T) {
	e := newEngine(t, planConfig())
	e.BoilerSystem(hb(t0, boiler.On, boiler.On))
	e.BoilerEvent(boiler.Event{Timestamp: t0.Add(-time.Minute), Event: boiler.EventHWOff, HW: boiler.Off, CH: boiler.Off})
	e.BoilerSystem(hb(t0.Add(-30*time.Second), boiler.Off, boiler.Off))
	if b := e.State().Boiler; boolStr(b.HW) != "on" || boolStr(b.CH) != "on" {
		t.Errorf("older inputs applied: hw %s ch %s, want on on", boolStr(b.HW), boolStr(b.CH))
	}
	e.BoilerEvent(boiler.Event{Timestamp: t0, Event: boiler.EventHWOff, HW: boiler.Off, CH: boiler.On})
	if b := e.State().Boiler; boolStr(b.HW) != "off" {
		t.Errorf("an input at the same time as the last: hw %s, want off", boolStr(b.HW))
	}
}

// A just-started engine hasn't been listening long enough to call the
// programmer silent: retained messages replay old programmer inputs (the
// fixture's retained HW event is 59 min older than its retained heartbeat).
// Silence is judged from the later of the last input and the engine's
// first event time.
func TestBoilerSilenceGraceAtStartup(t *testing.T) {
	cfg := planConfig()
	limit := time.Duration(float64(cfg.BoilerHeartbeat) * cfg.BoilerMissedHeartbeats)
	e := newEngine(t, cfg)
	e.TankState(uniform(left, t0, 50)) // tanktemp's first input: the clock starts here
	e.BoilerEvent(boiler.Event{Timestamp: t0.Add(-59 * time.Minute), Event: boiler.EventHWOn, HW: boiler.On, CH: boiler.Off})
	if b := e.State().Boiler; boolStr(b.HW) != "on" {
		t.Fatalf("a retained event at startup: hw %s, want on", boolStr(b.HW))
	}
	e.Tick(t0.Add(limit))
	if b := e.State().Boiler; boolStr(b.HW) != "on" {
		t.Fatalf("within the grace: hw %s, want on", boolStr(b.HW))
	}
	e.Tick(t0.Add(limit + time.Second))
	if b := e.State().Boiler; b.HW != nil {
		t.Errorf("silent for the limit after startup: hw %s, want unknown", boolStr(b.HW))
	}
	// The retained event may arrive first (as in the fixtures): a
	// programmer input's own time is old by nature, so the grace starts at
	// tanktemp's first input. The room's doesn't start it: statehouse's
	// retained reading is dated by the sensor's last report (#19).
	e = newEngine(t, cfg)
	e.BoilerEvent(boiler.Event{Timestamp: t0.Add(-59 * time.Minute), Event: boiler.EventHWOn, HW: boiler.On, CH: boiler.Off})
	e.TankState(uniform(left, t0, 50))
	if b := e.State().Boiler; boolStr(b.HW) != "on" {
		t.Errorf("a retained event, then the first sweep: hw %s, want on", boolStr(b.HW))
	}
}

// At a start the retained messages come in any order: an old programmer
// event, then the room, then the heartbeat, must not flick HW and CH to
// unknown in between (silence waits for tanktemp's first input).
func TestNoBoilerSilenceBeforeTanktemp(t *testing.T) {
	e := newEngine(t, planConfig())
	e.BoilerEvent(boiler.Event{Timestamp: t0.Add(-59 * time.Minute), Event: boiler.EventHWOff, HW: boiler.Off, CH: boiler.Off})
	e.RoomTemperature(t0, 25.7)
	if b := e.State().Boiler; boolStr(b.HW) != "off" || boolStr(b.CH) != "off" {
		t.Errorf("an old event, then the room: hw %s ch %s, want off off", boolStr(b.HW), boolStr(b.CH))
	}
}
