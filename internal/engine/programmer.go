package engine

import (
	"time"

	"github.com/sweeney/common/wire/boiler"
)

// programmer is what washhouse knows of the boiler programmer: its HW and
// CH switches, the time of the last input applied (a heartbeat, an event
// or a last will), the heartbeat interval, and whether silence has
// already made the switches unknown.
type programmer struct {
	hw, ch   boiler.Switch
	seen     bool
	at       time.Time
	interval time.Duration
	silent   bool
	missed   float64 // how many intervals without an input make it silent
}

func newProgrammer(interval time.Duration, missed float64) programmer {
	return programmer{interval: interval, missed: missed}
}

// older says whether at is before the last input applied.
func (p *programmer) older(at time.Time) bool { return p.seen && at.Before(p.at) }

// apply sets both switches as of at, unless at is older than the last
// input applied; it says whether it did.
func (p *programmer) apply(at time.Time, hw, ch boiler.Switch) bool {
	if p.older(at) {
		return false
	}
	p.seen, p.at, p.silent = true, at, false
	p.hw, p.ch = hw, ch
	return true
}

// setInterval takes a heartbeat's interval, unless the heartbeat is older
// than the last input applied.
func (p *programmer) setInterval(at time.Time, d time.Duration) {
	if !p.older(at) {
		p.interval = d
	}
}

// silence makes HW and CH unknown once now is more than missed intervals
// past the last input (or past started, tanktemp's first input, if later),
// and returns the limit it is dated at; ok is false when nothing changes.
// Nothing is judged before started: the retained messages at a start come
// in any order, and an old programmer event judged alone would flick HW
// and CH to unknown until its heartbeat arrives. The clock runs from the
// later of the two because retained messages replay old programmer inputs
// at a start (tanktemp's sweeps and meter carry current times).
func (p *programmer) silence(now, started time.Time) (at time.Time, ok bool) {
	if !p.seen || p.silent || started.IsZero() {
		return time.Time{}, false
	}
	from := p.at
	if started.After(from) {
		from = started
	}
	limit := from.Add(time.Duration(float64(p.interval) * p.missed))
	if !now.After(limit) {
		return time.Time{}, false
	}
	p.silent = true
	if p.hw == boiler.Unknown && p.ch == boiler.Unknown {
		return time.Time{}, false
	}
	p.hw, p.ch = boiler.Unknown, boiler.Unknown
	return limit, true
}
