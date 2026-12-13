package engine

import (
	"maps"
	"time"
)

// blindness is a tank's standing at event time: blind (not estimated,
// with since when it would have become so, and why), estimated, or
// neither (not heard from yet).
type blindness struct {
	blind     bool
	since     time.Time
	reason    FaultReason
	estimated bool
}

// faultDelays are how long a blind spell lasts before the tank is lost,
// and how long a lost tank must be estimated again to be restored.
type faultDelays struct{ after, restoreAfter time.Duration }

// faultSpell is one tank's blind spell: when it began (zero while the
// tank is estimated and not lost), why it is blind now, whether it is
// lost and when, and, while a lost tank is estimated again, its first
// estimated sweep since.
type faultSpell struct {
	blindSince time.Time
	reason     FaultReason
	lost       bool
	lostAt     time.Time
	goodSince  time.Time
}

// spellChange is what a judgement changed: the tank lost, or restored
// after a spell from since lasting duration.
type spellChange struct {
	lost, restored bool
	since          time.Time
	duration       time.Duration
}

// judge follows the spell at now: lost once it has lasted d.after,
// restored once a lost tank has been estimated again for d.restoreAfter,
// counted from lastAt, its first estimated sweep. A spell shorter than
// d.after leaves nothing behind; a lost tank that goes blind again
// before it is restored stays lost, its spell unbroken.
func (f *faultSpell) judge(now time.Time, b blindness, lastAt time.Time, d faultDelays) spellChange {
	switch {
	case b.blind:
		f.goodSince, f.reason = time.Time{}, b.reason
		if f.blindSince.IsZero() {
			f.blindSince = b.since
		}
		if !f.lost && now.Sub(f.blindSince) >= d.after {
			f.lost, f.lostAt = true, now
			return spellChange{lost: true, since: f.blindSince}
		}
	case !b.estimated:
		// Not heard from yet: neither blind nor good.
	case !f.lost:
		f.blindSince = time.Time{}
	default:
		if f.goodSince.IsZero() {
			f.goodSince = lastAt
		}
		if now.Sub(f.goodSince) >= d.restoreAfter {
			c := spellChange{restored: true, since: f.blindSince, duration: f.goodSince.Sub(f.blindSince)}
			*f = faultSpell{}
			return c
		}
	}
	return spellChange{}
}

// report is the fault State shows, with errs (tanktemp's error codes in
// the latest sweep): while the tank is blind, or lost and read again
// (with why it was lost); nil otherwise. lostSince is set while lost.
func (f *faultSpell) report(b blindness, errs map[string]int) (fault *Fault, lostSince *time.Time) {
	reason := f.reason // a lost tank read again: why it was lost
	if b.blind {
		reason = b.reason
	}
	if (b.blind || f.lost) && !f.blindSince.IsZero() {
		e := maps.Clone(errs)
		if e == nil {
			e = map[string]int{}
		}
		fault = &Fault{Since: f.blindSince, Reason: reason, Errors: e, Lost: f.lost}
		if f.lost {
			at := f.lostAt
			fault.LostAt = &at
		}
	}
	if f.lost {
		since := f.blindSince
		lostSince = &since
	}
	return fault, lostSince
}
