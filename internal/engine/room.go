package engine

import (
	"math"
	"time"
)

// room is the boiler room's temperature: the latest reading, as State's
// ambient_c shows it, and the readings smoothed in event time, which cold
// is judged against, held across gaps.
type room struct {
	readOK bool
	readAt time.Time
	readC  float64

	smoothOK bool
	smoothAt time.Time
	smoothC  float64
	tau      time.Duration // the smoothing's time constant
}

func newRoom(tau time.Duration) room { return room{tau: tau} }

// take takes a reading at at, unless it is older than the latest; it
// says whether it did. The smoothing: the first reading seeds it; each
// later one moves it 1 − exp(−Δt/τ) of the way, Δt the time since the
// previous reading, capped at τ so a reading after a long gap doesn't
// replace it (tanktemp's review of #25). Weighted by time, not by
// reading: the sensor reports on change, so readings bunch when the room
// moves (statehouse's review of #25).
func (r *room) take(at time.Time, tempC float64) bool {
	if r.readOK && at.Before(r.readAt) {
		return false
	}
	r.readOK, r.readAt, r.readC = true, at, tempC
	if math.IsNaN(tempC) || math.IsInf(tempC, 0) {
		return true
	}
	if !r.smoothOK {
		r.smoothOK, r.smoothAt, r.smoothC = true, at, tempC
		return true
	}
	dt := min(at.Sub(r.smoothAt), r.tau)
	if dt <= 0 {
		return true
	}
	r.smoothC += (1 - math.Exp(-dt.Seconds()/r.tau.Seconds())) * (tempC - r.smoothC)
	r.smoothAt = at
	return true
}

// latest is the latest reading, ok false before one or once it is older
// than stale at now.
func (r *room) latest(now time.Time, stale time.Duration) (float64, bool) {
	if !r.readOK || now.Sub(r.readAt) > stale {
		return 0, false
	}
	return r.readC, true
}

// smoothed is the smoothed room, ok false before the first reading.
func (r *room) smoothed() (float64, bool) { return r.smoothC, r.smoothOK }
