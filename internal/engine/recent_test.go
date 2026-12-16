package engine

import (
	"testing"
	"time"

	"github.com/sweeney/common/wire/tanktemp"
)

// The ring keeps the last keep draws, oldest first; a balance attaches to
// its draw; the list is the caller's, its balances too.
func TestRecentDraws(t *testing.T) {
	r := newRecentDraws(2)
	for _, id := range []string{"a", "b", "c"} {
		r.ended(DrawEnded{DrawID: id})
	}
	r.balanced(DrawBalanced{DrawID: "b", MaskedByReheat: true})
	r.balanced(DrawBalanced{DrawID: "a", MaskedByReheat: true}) // gone: nothing
	got := r.list()
	if len(got) != 2 || got[0].DrawID != "b" || got[1].DrawID != "c" {
		t.Fatalf("list %+v", got)
	}
	if got[0].Balanced == nil || !got[0].Balanced.MaskedByReheat || got[1].Balanced != nil {
		t.Errorf("balances %+v", got)
	}
	got[0].Balanced.MaskedByReheat = false
	got[1].DrawID = "x"
	if again := r.list(); !again[0].Balanced.MaskedByReheat || again[1].DrawID != "c" {
		t.Errorf("the list shares the ring: %+v", again)
	}
}

// Recent keeps the last RecentDraws ended draws, oldest first.
func TestRecentIsARing(t *testing.T) {
	cfg := planConfig()
	cfg.RecentDraws = 2
	e := newEngine(t, cfg)
	m := &meterSim{since: t0.Add(-time.Hour)}
	e.Meter(m.msg(t0, tanktemp.TriggerSweep, tanktemp.LevelOpen))
	var ids []string
	at := t0
	for i := 0; i < 3; i++ {
		at = at.Add(time.Hour)
		for _, x := range m.draw(e, at, 2+i, 10*time.Second) {
			if x.Type == EventDrawStarted {
				ids = append(ids, x.Draw.DrawID)
			}
		}
		e.Tick(at.Add(30 * time.Minute))
	}
	got := e.Recent()
	if len(got) != 2 || got[0].DrawID != ids[1] || got[1].DrawID != ids[2] || got[0].Litres != 3 || got[1].Litres != 4 {
		t.Errorf("recent %+v, want draws %v (3 L, 4 L)", got, ids[1:])
	}
	for _, r := range got {
		if r.Balanced == nil || r.Balanced.DrawID != r.DrawID {
			t.Errorf("recent %s: balance %+v, want its draw_balanced", r.DrawID, r.Balanced)
		}
	}
	got[0].DrawID = "changed"
	got[0].Balanced.DrawID = "changed"
	if r := e.Recent()[0]; r.DrawID == "changed" || r.Balanced.DrawID == "changed" {
		t.Error("Recent shares its buffer with the caller")
	}
	// A draw ended but not yet balanced is in Recent without its balance.
	at = at.Add(time.Hour)
	m.draw(e, at, 2, 10*time.Second)
	e.Tick(at.Add(10*time.Second + shareWait + time.Second))
	if got := e.Recent(); len(got) != 2 || got[1].Litres != 2 || got[1].Balanced != nil {
		t.Errorf("recent %+v, want the new draw last, unbalanced", got)
	}
}
