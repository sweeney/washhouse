package engine

import "time"

// systemInputs is what the system state is judged from, gathered across
// the tanks: whether any is heating; whether every one is cooling, and
// settled (its power known: no draw running or settling in its window);
// the warmest tank's mean (read only while every tank is cooling); the
// smoothed room; and whether a draw is running or held, from when.
type systemInputs struct {
	heating, cooling, settled bool
	warmest                   float64
	room                      float64
	roomOK                    bool
	drawing                   bool
	drawStart                 time.Time
}

// systemJudge is the system's state: its verdict, when it last changed
// (zero before the first change), and cold's held judgement.
type systemJudge struct {
	state SystemState
	since time.Time
	cold  bool

	onK, marginK float64 // cold within onK of the room, cleared past onK + marginK
}

func newSystemJudge(onK, marginK float64) systemJudge {
	return systemJudge{state: SystemUnknown, onK: onK, marginK: marginK}
}

// judge judges the state at now and returns its change, if any. drawing
// comes first; then heating (which clears cold); then cooling, and cold
// when the warmest tank's mean is near the room, with hysteresis. cold
// is judged only while every tank is cooling and settled, since a tank's
// mean dips while cold water comes in and recovers after (statehouse's
// review of #25); it is held otherwise, so a draw neither sets nor
// clears it. A change to drawing is dated at the draw's start, as its
// draw_started is, but never before the last change; any other at now.
func (j *systemJudge) judge(now time.Time, in systemInputs) (SystemChange, bool) {
	if in.heating {
		j.cold = false
	} else if in.cooling && in.settled && in.roomOK {
		d := in.warmest - in.room
		if j.cold {
			j.cold = !(d > j.onK+j.marginK)
		} else {
			j.cold = d <= j.onK
		}
	}
	st := SystemUnknown
	switch {
	case in.drawing:
		st = SystemDrawing
	case in.heating:
		st = SystemHeating
	case in.cooling && j.cold:
		st = SystemCold
	case in.cooling:
		st = SystemCooling
	}
	if st == j.state {
		return SystemChange{}, false
	}
	at := now
	if st == SystemDrawing {
		at = in.drawStart
		if at.Before(j.since) {
			at = j.since // never back
		}
	}
	c := SystemChange{State: st, Prev: j.state, Since: at}
	j.state, j.since = st, at
	return c, true
}
