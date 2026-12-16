package engine

// recentDraws is a ring of the last keep ended draws, oldest first, each
// with its balance once given.
type recentDraws struct {
	ring []DrawRecord
	keep int
}

func newRecentDraws(keep int) recentDraws { return recentDraws{keep: keep} }

// ended adds a draw, dropping the oldest once keep are held.
func (r *recentDraws) ended(d DrawEnded) {
	if len(r.ring) == r.keep {
		r.ring = append(r.ring[:0], r.ring[1:]...)
	}
	r.ring = append(r.ring, DrawRecord{DrawEnded: d})
}

// balanced attaches b to its draw, if the ring still holds it.
func (r *recentDraws) balanced(b DrawBalanced) {
	for i := range r.ring {
		if r.ring[i].DrawID == b.DrawID {
			x := b
			r.ring[i].Balanced = &x
		}
	}
}

// list is the ring, oldest first, as the caller's own copy.
func (r *recentDraws) list() []DrawRecord {
	out := append([]DrawRecord(nil), r.ring...)
	for i := range out {
		if b := out[i].Balanced; b != nil {
			x := *b
			out[i].Balanced = &x
		}
	}
	return out
}
