package engine

import "testing"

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
