package engine

import "time"

// sweepGroup says which tanktemp sweep the latest input was part of, and
// whether State should wait for the rest of it.
type sweepGroup struct {
	at          time.Time // the latest input's sweep; zero if it was no sweep's
	last        time.Time // the latest sweep's time, never cleared
	afterOutage bool      // the latest sweep came more than stale after the one before
	stale       time.Duration
}

func newSweepGroup(stale time.Duration) sweepGroup { return sweepGroup{stale: stale} }

// in notes that the latest input is part of tanktemp's sweep at at. The
// first input of each sweep says whether it comes after an outage: more
// than stale after the sweep before it. The first sweep of all counts as
// one, as its gap from the zero time is the longest Duration; it changes
// nothing, since no tank has been heard from yet.
func (g *sweepGroup) in(at time.Time) {
	g.at = at
	if at.After(g.last) {
		g.afterOutage = at.Sub(g.last) > g.stale
		g.last = at
	}
}

// end notes an input that is no sweep's: it ends any hold.
func (g *sweepGroup) end() { g.at = time.Time{} }

// pending says whether the sweep the latest input was part of is still
// arriving at now, given each heard-from tank's latest sweep: a tank that
// isn't stale hasn't swept at its time yet. After an outage every tank
// heard from is waited for, stale or not: they come back together, in
// this sweep (sweeney/washhouse#34). Otherwise a stale tank isn't, so one
// that has gone silent can't hold every sweep. The hold lasts at most
// stale past the sweep's time, and an input that is no sweep's ends it,
// so a sweep that never completes (one cancelled at shutdown, a lost
// message) can't hold State indefinitely (tanktemp's review of #14).
func (g *sweepGroup) pending(now time.Time, tanks []time.Time) bool {
	if g.at.IsZero() || now.Sub(g.at) > g.stale {
		return false
	}
	for _, at := range tanks {
		if at.Before(g.at) && (g.afterOutage || g.at.Sub(at) <= g.stale) {
			return true
		}
	}
	return false
}
