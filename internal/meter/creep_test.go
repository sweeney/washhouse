package meter

import (
	"math"
	"testing"
	"time"
)

// sweeney/washhouse#22: a long reed closure is where the pointer stopped,
// not slow flow. A small draw that ends with the pointer on the magnet
// leaves the reed closed until the next water moves it (about 1 in 4: the
// reed is closed for about 23% of a turn). tanktemp's eight-day replay
// found 36 litres classed as creep, all in the day, none overnight: real
// one-litre draws. So a lone litre is a one-litre draw whatever its closed
// time, and a continuous flow (creep) is only a regular run of them.

// lone feeds a litre at at whose reed stays closed for closed, and returns
// the events.
func lone(c *Consumer, s *sim, at time.Time, closed time.Duration) []Event {
	return feedAll(c, s.litre(at, closed))
}

func TestALoneLongClosedLitreIsADraw(t *testing.T) {
	c := newConsumer(t, planConfig())
	s := newSim(t0)
	ev := lone(c, s, t0.Add(time.Second), 5*time.Minute)
	ev = append(ev, c.Tick(t0.Add(time.Hour))...)
	lit := ofType(ev, EventLitre)
	if len(lit) != 1 || lit[0].Litre.Creep || lit[0].Litre.DrawID == "" || *lit[0].Litre.ClosedMS != 300000 {
		t.Fatalf("litre %+v, want a draw's, its closed time kept", lit)
	}
	d := endedDraws(ev)
	if len(d) != 1 || d[0].Litres != 1 || !d[0].Start.Equal(t0.Add(time.Second)) || d[0].Kind != KindTap {
		t.Fatalf("draws %+v, want one 1 L tap draw", d)
	}
	if len(ofType(ev, EventContinuousFlowStarted)) != 0 {
		t.Error("one lone litre started a continuous flow")
	}
}

// Lone long-closed litres at a steady spacing are a continuous flow, once
// CreepMinLitres of them are regular (gaps within CreepSpread of their
// median). The ones before were already given as one-litre draws; the
// flow starts at the litre that completes the run, and takes the later
// ones while they come within CreepWindow.
func TestARegularRunBecomesAContinuousFlow(t *testing.T) {
	cfg := planConfig()
	c := newConsumer(t, cfg)
	s := newSim(t0)
	var ev []Event
	at := func(i int) time.Time { return t0.Add(time.Duration(i) * 10 * time.Minute) }
	for i := 0; i < 7; i++ {
		ev = append(ev, lone(c, s, at(i), 2*time.Minute)...)
	}
	if n := len(endedDraws(ev)); n != testTuning().creepMinLitres-1 {
		t.Errorf("%d one-litre draws before the flow, want %d", n, testTuning().creepMinLitres-1)
	}
	st := ofType(ev, EventContinuousFlowStarted)
	if len(st) != 1 {
		t.Fatalf("%d flows started, want 1: %+v", len(st), ev)
	}
	first := at(testTuning().creepMinLitres - 1)
	if f := st[0].Flow; !f.Since.Equal(first) || !st[0].At.Equal(first) || f.Pulses != 1 || math.Abs(f.FlowLPerMin-0.1) > 1e-9 {
		t.Errorf("flow %+v at %v, want since %v, 1 litre, 0.1 L/min (the run's spacing)", f, st[0].At, first)
	}
	creep := 0
	for _, l := range ofType(ev, EventLitre) {
		if l.Litre.Creep {
			creep++
		}
	}
	if creep != 3 {
		t.Errorf("%d creep litres, want 3 (the 5th to the 7th)", creep)
	}
	fl, ok := c.Flow()
	if !ok || fl.Pulses != 3 || !fl.Last.Equal(at(6)) {
		t.Fatalf("running flow %+v %v", fl, ok)
	}
	end := at(6).Add(testTuning().creepWindow)
	if ev := c.Tick(end.Add(-time.Millisecond)); len(ofType(ev, EventContinuousFlowEnded)) != 0 {
		t.Fatalf("ended early: %+v", ev)
	}
	en := ofType(c.Tick(end), EventContinuousFlowEnded)
	if len(en) != 1 || !en[0].At.Equal(end) || en[0].Flow.Pulses != 3 {
		t.Fatalf("ended %+v", en)
	}
}

// People's small draws aren't regular: gaps of 3, 20, 7, 40 and 12 min
// stay one-litre draws.
func TestAnIrregularRunStaysDraws(t *testing.T) {
	c := newConsumer(t, planConfig())
	s := newSim(t0)
	at := t0
	ev := lone(c, s, at, 2*time.Minute)
	for _, g := range []int{3, 20, 7, 40, 12} {
		at = at.Add(time.Duration(g) * time.Minute)
		ev = append(ev, lone(c, s, at, 2*time.Minute)...)
	}
	ev = append(ev, c.Tick(at.Add(time.Hour))...)
	if n := len(endedDraws(ev)); n != 6 || len(ofType(ev, EventContinuousFlowStarted)) != 0 {
		t.Errorf("%d draws, flows %d: want 6 draws, no flow", n, len(ofType(ev, EventContinuousFlowStarted)))
	}
}

// A gap longer than CreepWindow breaks a run: it counts again from there.
func TestAGapPastTheWindowRestartsTheRun(t *testing.T) {
	cfg := planConfig()
	c := newConsumer(t, cfg)
	s := newSim(t0)
	var ev []Event
	at := t0
	for i := 0; i < testTuning().creepMinLitres-1; i++ {
		ev = append(ev, lone(c, s, at, 2*time.Minute)...)
		at = at.Add(10 * time.Minute)
	}
	at = at.Add(testTuning().creepWindow) // the gap: more than CreepWindow since the last
	for i := 0; i < testTuning().creepMinLitres-1; i++ {
		ev = append(ev, lone(c, s, at, 2*time.Minute)...)
		at = at.Add(10 * time.Minute)
	}
	if n := len(ofType(ev, EventContinuousFlowStarted)); n != 0 {
		t.Fatalf("a flow across the gap: %d", n)
	}
	ev = lone(c, s, at, 2*time.Minute)
	if n := len(ofType(ev, EventContinuousFlowStarted)); n != 1 {
		t.Errorf("the run after the gap reached %d: %d flows, want 1", testTuning().creepMinLitres, n)
	}
}

// Only a long-closed lone litre is a candidate: a lone litre whose reed
// opened at once is a draw, however regular.
func TestShortClosedLitresAreNoRun(t *testing.T) {
	c := newConsumer(t, planConfig())
	s := newSim(t0)
	var ev []Event
	for i := 0; i < 8; i++ {
		ev = append(ev, lone(c, s, t0.Add(time.Duration(i)*10*time.Minute), 3*time.Second)...)
	}
	if n := len(ofType(ev, EventContinuousFlowStarted)); n != 0 {
		t.Errorf("short-closed litres made %d flows", n)
	}
}

// The run is judged regular when every gap is within CreepSpread of the
// gaps' median: exactly at the edge counts, a millisecond past doesn't.
func TestCreepSpreadEdge(t *testing.T) {
	for _, tc := range []struct {
		last time.Duration
		flow bool
	}{
		{13 * time.Minute, true},                   // median 10, +30%
		{13*time.Minute + time.Millisecond, false}, // just past
	} {
		c := newConsumer(t, planConfig())
		s := newSim(t0)
		at := t0
		ev := lone(c, s, at, 2*time.Minute)
		for _, g := range []time.Duration{10 * time.Minute, 10 * time.Minute, 10 * time.Minute, tc.last} {
			at = at.Add(g)
			ev = append(ev, lone(c, s, at, 2*time.Minute)...)
		}
		if got := len(ofType(ev, EventContinuousFlowStarted)) == 1; got != tc.flow {
			t.Errorf("last gap %v: flow %v, want %v", tc.last, got, tc.flow)
		}
	}
}

// The default tuning is valid: every interval above 0, a run of at least
// two, a spread in (0, 1], draw_updated on (statehouse relies on it).
func TestDefaultTuning(t *testing.T) {
	tu := defaultTuning
	for name, d := range map[string]time.Duration{"drawEnd": tu.drawEnd, "creepClosed": tu.creepClosed,
		"creepWindow": tu.creepWindow, "staleAfter": tu.staleAfter, "updateEvery": tu.updateEvery} {
		if d <= 0 {
			t.Errorf("%s %v, want above 0", name, d)
		}
	}
	if tu.creepMinLitres < 2 || !(tu.creepSpread > 0 && tu.creepSpread <= 1) {
		t.Errorf("creep run %d, spread %v", tu.creepMinLitres, tu.creepSpread)
	}
}

// Candidates each more than CreepWindow after the last are no run, however
// regular: every one starts the run again.
func TestRegularButBeyondTheWindowIsNoRun(t *testing.T) {
	cfg := planConfig()
	c := newConsumer(t, cfg)
	s := newSim(t0)
	var ev []Event
	for i := 0; i < 2*testTuning().creepMinLitres; i++ {
		ev = append(ev, lone(c, s, t0.Add(time.Duration(i)*(testTuning().creepWindow+time.Minute)), 2*time.Minute)...)
	}
	if n := len(ofType(ev, EventContinuousFlowStarted)); n != 0 {
		t.Errorf("litres %v apart made %d flows, want none", testTuning().creepWindow+time.Minute, n)
	}
}

// An ordinary draw between candidates breaks the run: a drip doesn't stop
// for someone using a tap, but people's small draws and their ordinary
// ones interleave (tanktemp's review of #23: 7 of the 13 links between
// candidates in eight days had a draw in between).
func TestAnOrdinaryDrawBreaksTheRun(t *testing.T) {
	cfg := planConfig()
	c := newConsumer(t, cfg)
	s := newSim(t0)
	var ev []Event
	at := func(i int) time.Time { return t0.Add(time.Duration(i) * 10 * time.Minute) }
	for i := 0; i < testTuning().creepMinLitres-1; i++ {
		ev = append(ev, lone(c, s, at(i), 2*time.Minute)...)
	}
	// a 3 L draw between the 4th and 5th candidates
	msgs, _ := s.run(at(testTuning().creepMinLitres-2).Add(5*time.Minute), 3, 10*time.Second, 0.25)
	ev = append(ev, feedAll(c, msgs)...)
	ev = append(ev, lone(c, s, at(testTuning().creepMinLitres-1), 2*time.Minute)...)
	ev = append(ev, c.Tick(at(testTuning().creepMinLitres+5))...)
	if n := len(ofType(ev, EventContinuousFlowStarted)); n != 0 {
		t.Errorf("a run across an ordinary draw made %d flows, want none", n)
	}
}

// TakeCreep copies what it takes: the settling litre, with its closed
// time, the candidates and the flow are the new consumer's own, so neither
// consumer can change the other's (tanktemp's review of #32).
func TestTakeCreepCopies(t *testing.T) {
	closed := int64(15000)
	old := &Consumer{
		pend:  &counted{at: t0, pulses: 1, k: 1, closed: &closed, long: true},
		cands: []time.Time{t0.Add(-5 * time.Minute)},
		flow:  &flowState{f: ContinuousFlow{Since: t0, Last: t0, Litres: 1}, secPerL: []float64{300}},
	}
	c := &Consumer{}
	c.TakeCreep(old)
	if c.pend == nil || c.pend.closed == nil || *c.pend.closed != 15000 || !c.pend.long || !c.pend.at.Equal(t0) {
		t.Fatalf("taken pend %+v, want old's, closed 15000", c.pend)
	}
	*old.pend.closed = 1
	old.cands[0] = t0
	old.flow.secPerL[0] = 1
	old.flow.f.Litres = 9
	if *c.pend.closed != 15000 || c.pend == old.pend || !c.cands[0].Equal(t0.Add(-5*time.Minute)) ||
		c.flow.secPerL[0] != 300 || c.flow.f.Litres != 1 {
		t.Errorf("the taken state shares old's: pend %+v closed %d, cands %v, flow %+v", c.pend, *c.pend.closed, c.cands, c.flow)
	}
}
