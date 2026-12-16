package engine

import (
	"testing"
	"time"
)

// A blind spell: lost once it has lasted faultAfter, dated from when the
// tank went blind; a short spell leaves nothing; a lost tank estimated
// again is restored once its first good sweep is restoreAfter old, and
// blind again before then stays lost, its spell unbroken; a tank not
// heard from yet changes nothing.
func TestFaultSpell(t *testing.T) {
	t0 := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	d := faultDelays{after: 5 * time.Minute, restoreAfter: 2 * time.Minute}
	blind := func(since time.Time) blindness { return blindness{blind: true, since: since, reason: FaultStale} }
	good := blindness{estimated: true}
	var f faultSpell

	if c := f.judge(t0.Add(4*time.Minute), blind(t0), time.Time{}, d); c != (spellChange{}) || f.blindSince != t0 {
		t.Fatalf("short: %+v %+v", c, f)
	}
	if c := f.judge(t0.Add(4*time.Minute+30*time.Second), good, t0.Add(4*time.Minute), d); c != (spellChange{}) || !f.blindSince.IsZero() {
		t.Fatalf("a short spell left %+v %+v", c, f)
	}
	f.judge(t0.Add(10*time.Minute), blind(t0.Add(6*time.Minute)), time.Time{}, d)
	c := f.judge(t0.Add(11*time.Minute), blind(t0.Add(7*time.Minute)), time.Time{}, d)
	if !c.lost || !f.lost || f.lostAt != t0.Add(11*time.Minute) || f.blindSince != t0.Add(6*time.Minute) {
		t.Fatalf("lost: %+v %+v", c, f)
	}
	if c := f.judge(t0.Add(12*time.Minute), good, t0.Add(12*time.Minute), d); c != (spellChange{}) || f.goodSince != t0.Add(12*time.Minute) {
		t.Fatalf("first good: %+v %+v", c, f)
	}
	f.judge(t0.Add(13*time.Minute), blind(t0.Add(13*time.Minute)), time.Time{}, d)
	if !f.lost || f.blindSince != t0.Add(6*time.Minute) || !f.goodSince.IsZero() {
		t.Fatalf("blind again: %+v", f)
	}
	if c := f.judge(t0.Add(14*time.Minute), blindness{}, time.Time{}, d); c != (spellChange{}) || !f.lost {
		t.Fatalf("not heard from: %+v %+v", c, f)
	}
	f.judge(t0.Add(15*time.Minute), good, t0.Add(15*time.Minute), d)
	c = f.judge(t0.Add(17*time.Minute), good, t0.Add(17*time.Minute), d)
	if !c.restored || c.since != t0.Add(6*time.Minute) || c.duration != 9*time.Minute || f.lost || !f.blindSince.IsZero() {
		t.Fatalf("restored: %+v %+v", c, f)
	}
}

// The fault State shows: while blind, or lost and read again (with why it
// was lost); nil otherwise; its errors never nil.
func TestFaultSpellReport(t *testing.T) {
	t0 := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	var f faultSpell
	if fl, ls := f.report(blindness{}, nil); fl != nil || ls != nil {
		t.Errorf("no spell: %+v %v", fl, ls)
	}
	f.judge(t0, blindness{blind: true, since: t0, reason: FaultProbes}, time.Time{}, faultDelays{after: 0, restoreAfter: time.Hour})
	fl, ls := f.report(blindness{blind: true, since: t0, reason: FaultProbes}, nil)
	if fl == nil || fl.Errors == nil || !fl.Lost || fl.LostAt == nil || ls == nil || *ls != t0 || fl.Reason != FaultProbes {
		t.Fatalf("lost: %+v %v", fl, ls)
	}
	f.judge(t0.Add(time.Minute), blindness{estimated: true}, t0.Add(time.Minute), faultDelays{restoreAfter: time.Hour})
	if fl, _ := f.report(blindness{estimated: true}, map[string]int{"x": 1}); fl == nil || fl.Reason != FaultProbes || fl.Errors["x"] != 1 {
		t.Errorf("lost, read again: %+v", fl)
	}
}
