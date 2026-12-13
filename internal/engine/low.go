package engine

// lowLatch is low_hot_water's held value, with hysteresis: set when the
// usable litres fall below level, cleared only once they are above level
// plus margin; nil before the first judgement.
type lowLatch struct {
	held          *bool
	level, margin float64
}

func newLowLatch(level, margin float64) lowLatch { return lowLatch{level: level, margin: margin} }

// judge takes the system's usable_l40_low, every tank known.
func (l *lowLatch) judge(u float64) {
	var low bool
	if l.held != nil && *l.held {
		low = !l.enough(u)
	} else {
		low = u < l.level
	}
	l.held = &low
}

// judgePartial takes the known tanks' usable_l40_low while some are
// blind: enough to clear the level and margin clears the latch, since
// the blind tanks can only add to it; otherwise it is held for when
// every tank is known again.
func (l *lowLatch) judgePartial(u float64) {
	if l.enough(u) {
		low := false
		l.held = &low
	}
}

// enough says whether u clears the level and the margin.
func (l *lowLatch) enough(u float64) bool { return u > l.level+l.margin }

// value is the held value, the caller's own; nil before a judgement.
func (l *lowLatch) value() *bool {
	if l.held == nil {
		return nil
	}
	v := *l.held
	return &v
}
