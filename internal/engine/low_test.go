package engine

import "testing"

// low_hot_water's latch: unknown until judged; set below the level; once
// set, cleared only above the level plus the margin. A partial total
// that clears both clears it; one that doesn't leaves it held.
func TestLowLatch(t *testing.T) {
	l := newLowLatch(30, 10)
	if l.value() != nil {
		t.Fatal("judged before any total")
	}
	steps := []struct {
		partial bool
		u       float64
		want    bool
	}{
		{false, 31, false},
		{false, 29.9, true},
		{false, 39, true},   // inside the margin: held
		{false, 40, true},   // at level + margin: held
		{true, 35, true},    // a partial inside: held
		{true, 40.1, false}, // a partial clear of both: cleared
		{false, 29, true},
		{false, 40.1, false},
		{false, 35, false}, // inside the margin, from clear: stays clear
	}
	for i, s := range steps {
		if s.partial {
			l.judgePartial(s.u)
		} else {
			l.judge(s.u)
		}
		if v := l.value(); v == nil || *v != s.want {
			t.Fatalf("step %d (%+v): %v", i, s, v)
		}
	}
	v := l.value()
	*v = true
	if *l.value() {
		t.Error("value shares the latch")
	}
	if !l.enough(40.1) || l.enough(40) {
		t.Error("enough is above level + margin")
	}
}
