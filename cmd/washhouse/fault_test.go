package main

import (
	"bytes"
	"fmt"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/sweeney/common/mqttpub"
	"github.com/sweeney/common/mqttpub/mqttpubtest"
	"github.com/sweeney/common/wire/washhouse"
)

// The right tank's bus failing for 46 h (right-bus-lost): its blind sweeps
// are neither feed errors nor a log line each; the loss and the restore are
// one line each; /healthz is degraded while it is lost, naming it, and ok
// once it is restored (sweeney/washhouse#17).
func TestABlindTankOnHealthAndInTheLog(t *testing.T) {
	var logged bytes.Buffer
	lc := localConfig{MQTT: mqttConfig{BaseTopic: "water/hot", TanktempTopic: "water/hot/tanktemp", BoilerTopic: "energy/boiler/sensor"}}
	c := &clock{}
	s, err := newService(lc, exampleDoc(t, nil), &mqttpubtest.Fake{}, c.now, log.New(&logged, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	lost := start.Add(30*time.Minute + 17*time.Second + 5*time.Minute) // since 0:30:17, plus tank_fault_after
	back := start.Add(46*time.Hour + 53*time.Minute + 23*time.Second)
	checked := map[string]bool{}
	for _, l := range readLines(t, "../../testdata/fixtures/right-bus-lost.log.gz") {
		c.t = l.at
		s.handle(mqttpub.Received{Topic: l.topic, Payload: l.payload})
		switch {
		case !checked["before"] && l.at.After(lost.Add(-time.Minute)):
			checked["before"] = true
			if r := s.report(true, c.t); r.Status != "ok" {
				t.Errorf("blind under tank_fault_after: %s %q, want ok", r.Status, r.Detail)
			}
		case !checked["lost"] && l.at.After(lost.Add(time.Minute)):
			checked["lost"] = true
			r := s.report(true, c.t)
			if r.Status != "degraded" || !strings.Contains(r.Detail, "hot_water_cylinder_right") ||
				!strings.Contains(r.Detail, "blind since 2001-01-01T00:30:17Z") || !strings.Contains(r.Detail, "probes") {
				t.Errorf("lost: %s %q, want degraded naming the right tank, since and why", r.Status, r.Detail)
			}
			var tanks []healthTank
			for _, f := range r.Fields {
				if f.Key == "tanks" {
					tanks, _ = f.Value.([]healthTank)
				}
			}
			if len(tanks) != 2 || tanks[1].Fault == nil || tanks[1].Fault.LostAt == nil {
				t.Errorf("lost: /healthz tanks %+v, want the right's fault with lost_at", tanks)
			}
		case !checked["restored"] && l.at.After(back.Add(3*time.Minute)):
			checked["restored"] = true
			if r := s.report(true, c.t); r.Status != "ok" {
				t.Errorf("restored: %s %q, want ok", r.Status, r.Detail)
			}
		}
	}
	if len(checked) != 3 {
		t.Fatalf("checked %v: the fixture ended early", checked)
	}
	if h := s.health(); h.feedErrors != 0 {
		t.Errorf("%d feed errors: a blind tank's sweeps aren't errors", h.feedErrors)
	}
	out := logged.String()
	if n := strings.Count(out, "fewer than two usable probes"); n != 0 {
		t.Errorf("the blind sweeps logged %d times", n)
	}
	if n, m := strings.Count(out, "hot_water_cylinder_right lost"), strings.Count(out, "hot_water_cylinder_right restored"); n != 1 || m != 1 {
		t.Errorf("logged the loss %d times and the restore %d, want once each:\n%s", n, m, out)
	}
}

// A restore that comes due on tanktemp's status, not on a sweep, is still
// published and logged (sweeney/washhouse#33). right-bus-lost: reading
// again from 46:53:23, so restored from 46:55:23 (tank_restore_after 2m).
// The recording stops just short of that, and a status heartbeat is the
// first input after it.
func TestARestoreOnAStatusIsPublished(t *testing.T) {
	var logged bytes.Buffer
	lc := localConfig{MQTT: mqttConfig{BaseTopic: "water/hot", TanktempTopic: "water/hot/tanktemp", BoilerTopic: "energy/boiler/sensor"}}
	fake, c := &mqttpubtest.Fake{}, &clock{}
	s, err := newService(lc, exampleDoc(t, nil), fake, c.now, log.New(&logged, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	since := start.Add(30*time.Minute + 17*time.Second)
	due := start.Add(46*time.Hour + 55*time.Minute + 23*time.Second)
	for _, l := range readLines(t, "../../testdata/fixtures/right-bus-lost.log.gz") {
		if !l.at.Before(due) {
			break
		}
		c.t = l.at
		s.handle(mqttpub.Received{Topic: l.topic, Payload: l.payload})
	}
	at := due.Add(2 * time.Second)
	c.t = at
	s.handle(mqttpub.Received{Topic: "water/hot/tanktemp/status", Payload: []byte(`{"online":true,"event":"HEARTBEAT",` +
		`"timestamp":"` + at.Format(time.RFC3339) + `","version":"fixture","ready":true,"uptime_s":425000,` +
		`"tanks":["hot_water_cylinder_left","hot_water_cylinder_right"],"meters":["hot_water_meter"],` +
		`"sensors_ok":10,"sensors_failed":0,"unexpected":[],"startup_problems":[]}`)})
	if h := s.health(); h.feedErrors != 0 {
		t.Fatalf("%d feed errors: the status wasn't taken", h.feedErrors)
	}
	var restored []washhouse.Event
	for _, m := range fake.Snapshot() {
		if e, err := washhouse.DecodeEvent([]byte(m.Payload)); m.Topic == "water/hot/events" && err == nil &&
			e.Event == washhouse.EventTankRestored {
			restored = append(restored, e)
		}
	}
	if len(restored) != 1 || !restored[0].Timestamp.Equal(at) || !restored[0].TankRestored.LostSince.Equal(since) {
		t.Errorf("tank_restored %d (%+v), want one at the status, %v, lost since %v", len(restored), restored, at, since)
	}
	if !strings.Contains(logged.String(), "hot_water_cylinder_right restored") {
		t.Errorf("the restore isn't in the log:\n%s", logged.String())
	}
}

// tanktemp's sweeps stop, and its status heartbeat 135 s after the last is
// the input that crosses thermal.stale_after (2 min). Both tanks are
// published blind and unknown, with the state beside them. Before, the
// tanks were blind but still "cooling", the wire refused that, and the
// whole publish for the input was dropped (sweeney/washhouse#35).
func TestTanksGoingStaleOnAStatusArePublished(t *testing.T) {
	s, fake, c := newTestService(t, "water/hot")
	lastSweep := time.Date(2001, 1, 1, 0, 20, 0, 0, time.UTC)
	for _, l := range readLines(t, "../../testdata/fixtures/right-bus-lost.log.gz") {
		if l.at.After(lastSweep.Add(5 * time.Second)) { // after both tanks' 00:20:00 sweep
			break
		}
		c.t = l.at
		s.handle(mqttpub.Received{Topic: l.topic, Payload: l.payload})
	}
	at := lastSweep.Add(135 * time.Second)
	c.t = at
	before := len(fake.Snapshot())
	s.handle(mqttpub.Received{Topic: "water/hot/tanktemp/status", Payload: []byte(`{"online":true,"event":"HEARTBEAT",` +
		`"timestamp":"` + at.Format(time.RFC3339) + `","version":"fixture","ready":true,"uptime_s":257700,` +
		`"tanks":["hot_water_cylinder_left","hot_water_cylinder_right"],"meters":["hot_water_meter"],` +
		`"sensors_ok":10,"sensors_failed":0,"unexpected":[],"startup_problems":[]}`)})
	if h := s.health(); h.publishErrors != 0 || h.feedErrors != 0 {
		t.Fatalf("%d publish errors, %d feed errors, want none", h.publishErrors, h.feedErrors)
	}
	tanks, states := map[string]washhouse.Tank{}, 0
	for _, m := range fake.Snapshot()[before:] {
		switch {
		case strings.HasPrefix(m.Topic, "water/hot/tank/"):
			tk, err := washhouse.DecodeTank([]byte(m.Payload))
			if err != nil {
				t.Fatalf("%s: %v", m.Topic, err)
			}
			tanks[tk.DeviceID] = tk
		case m.Topic == "water/hot/state":
			states++
		}
	}
	if len(tanks) != 2 || states != 1 {
		t.Fatalf("published %d tank messages and %d states for the status, want both tanks and one state", len(tanks), states)
	}
	for id, tk := range tanks {
		if tk.State != washhouse.StateUnknown || tk.Fault == nil || tk.Fault.Reason != washhouse.FaultStale {
			t.Errorf("%s: state %s, fault %+v, want unknown with a stale fault", id, tk.State, tk.Fault)
		}
	}
}

// After an outage, the first sweep back publishes one state, complete,
// once both tanks' states are in: not one with the right tank missing and
// then another (sweeney/washhouse#34). right-bus-lost to its 00:10:00
// sweep; then tanktemp is silent, the clock ticking as it does live, until
// its 00:20:00 sweep.
func TestTheFirstSweepAfterAnOutagePublishesOneState(t *testing.T) {
	s, fake, c := newTestService(t, "water/hot")
	lines := readLines(t, "../../testdata/fixtures/right-bus-lost.log.gz")
	down, back := time.Date(2001, 1, 1, 0, 10, 5, 0, time.UTC), time.Date(2001, 1, 1, 0, 20, 0, 0, time.UTC)
	i := 0
	for ; lines[i].at.Before(down); i++ {
		c.t = lines[i].at
		s.handle(mqttpub.Received{Topic: lines[i].topic, Payload: lines[i].payload})
	}
	for c.t = down.Add(30 * time.Second); c.t.Before(back); c.t = c.t.Add(30 * time.Second) {
		s.tick()
	}
	for lines[i].at.Before(back) {
		i++ // the outage: tanktemp sends nothing
	}
	before := len(fake.Snapshot())
	for ; !lines[i].at.After(back.Add(5 * time.Second)); i++ { // its meter reading and both tanks' states
		c.t = lines[i].at
		s.handle(mqttpub.Received{Topic: lines[i].topic, Payload: lines[i].payload})
	}
	var states []washhouse.State
	for _, m := range fake.Snapshot()[before:] {
		if m.Topic == "water/hot/state" {
			st, err := washhouse.DecodeState([]byte(m.Payload))
			if err != nil {
				t.Fatal(err)
			}
			states = append(states, st)
		}
	}
	if len(states) != 1 {
		var parts []string
		for _, st := range states {
			parts = append(parts, fmt.Sprintf("partial %+v", st.Partial))
		}
		t.Fatalf("%d states for the sweep, want 1 (%s)", len(states), strings.Join(parts, "; "))
	}
	if st := states[0]; !st.Timestamp.Equal(back) || st.Partial != nil || len(st.Tanks) != 2 {
		t.Errorf("the state at %v, partial %+v: want both tanks' sweep at %v, no partial", st.Timestamp, st.Partial, back)
	}
	if h := s.health(); h.publishErrors != 0 {
		t.Errorf("%d publish errors", h.publishErrors)
	}
}

// A behaviour reload carries the tanks' blind spells (TakeFaults), so a
// reload mid-fault neither loses the fault nor declares the loss again
// (sweeney/washhouse#27): tank_lost and tank_restored come once each, at
// the times they would with no reload. right-bus-lost: blind since
// 0:30:17, lost at 0:35:17 (tank_fault_after 5m), reading again at
// 46:53:23, restored 2 min later (tank_restore_after 2m). A reload that
// shortens a delay past the point the spell has reached makes its event
// at the next input, never inside the reload, whose replay publishes
// nothing (greenhouse's review of #28).
func TestAReloadKeepsTheFaults(t *testing.T) {
	start := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	since := start.Add(30*time.Minute + 17*time.Second)
	back := start.Add(46*time.Hour + 53*time.Minute + 23*time.Second)
	lines := readLines(t, "../../testdata/fixtures/right-bus-lost.log.gz")
	recent := replace(`"recent_draws": 50,`, `"recent_draws": 40,`)
	for _, c := range []struct {
		name   string
		reload time.Time
		edit   func(string) string
		// When tank_lost and tank_restored should come: zero is "at the
		// event time of the first input after the reload".
		lostAt, restoredAt time.Time
	}{
		{"blind, not yet lost", since.Add(2 * time.Minute), recent, since.Add(5 * time.Minute), back.Add(2 * time.Minute)},
		{"lost", start.Add(time.Hour), recent, since.Add(5 * time.Minute), back.Add(2 * time.Minute)},
		{"reading again, not yet restored", back.Add(time.Minute), recent, since.Add(5 * time.Minute), back.Add(2 * time.Minute)},
		{"tank_fault_after shortened past the spell", since.Add(3*time.Minute + 13*time.Second),
			replace(`"tank_fault_after": "5m",`, `"tank_fault_after": "2m",`), time.Time{}, back.Add(2 * time.Minute)},
		{"tank_restore_after shortened past the recovery", back.Add(time.Minute),
			replace(`"tank_restore_after": "2m",`, `"tank_restore_after": "30s",`), since.Add(5 * time.Minute), time.Time{}},
	} {
		s, fake, clk := newTestService(t, "water/hot")
		reloaded, after := false, time.Time{}
		for _, l := range lines {
			first := false
			if !reloaded && l.at.After(c.reload) {
				reloaded, first = true, true
				if changed, err := s.apply(exampleDoc(t, c.edit)); err != nil || !changed {
					t.Fatalf("%s: reload changed %v, err %v", c.name, changed, err)
				}
			}
			clk.t = l.at
			s.handle(mqttpub.Received{Topic: l.topic, Payload: l.payload})
			if first {
				after = s.eng.State().At
			}
		}
		if !reloaded {
			t.Fatalf("%s: the fixture ended before the reload", c.name)
		}
		var lost, restored []washhouse.Event
		for _, m := range fake.Snapshot() {
			if m.Topic != "water/hot/events" {
				continue
			}
			e, err := washhouse.DecodeEvent([]byte(m.Payload))
			switch {
			case err != nil:
			case e.Event == washhouse.EventTankLost:
				lost = append(lost, e)
			case e.Event == washhouse.EventTankRestored:
				restored = append(restored, e)
			}
		}
		at := func(want time.Time) time.Time {
			if want.IsZero() {
				return after
			}
			return want
		}
		if len(lost) != 1 || !lost[0].TankLost.Since.Equal(since) || !lost[0].Timestamp.Equal(at(c.lostAt)) {
			t.Errorf("%s: tank_lost %d (%+v), want one at %v, since %v", c.name, len(lost), lost, at(c.lostAt), since)
		}
		if len(restored) != 1 || !restored[0].TankRestored.LostSince.Equal(since) ||
			!restored[0].Timestamp.Equal(at(c.restoredAt)) || restored[0].TankRestored.DurationS != washhouse.Num(back.Sub(since).Seconds()) {
			t.Errorf("%s: tank_restored %d (%+v), want one at %v, lost since %v, for %v", c.name, len(restored), restored,
				at(c.restoredAt), since, back.Sub(since))
		}
	}
}
