// Package cylinder models a hot-water cylinder's shape: a vertical cylinder
// with a shallow spherical-cap dome top and bottom, whose straight length is
// solved so the cylinder holds its rated capacity. It slices the water into
// thin horizontal layers, each with a height and a volume, for the profile
// and estimate packages to integrate over.
//
// It is a port of the cylinder model in tanktemp's avail.py and keeps that
// script's arithmetic (midpoint-rule slices, the same order of operations)
// so the two agree to rounding; internal/estimate's parity test checks it.
// The cylinder's geometry comes from washhouse's config (most of it
// guessed, see docs/HOT-WATER-SYSTEM.md §6); how finely it is sliced is
// this package's tuning. Tests take avail.py's values from
// internal/estimate/testdata/parity.json.
package cylinder

import (
	"errors"
	"fmt"
	"math"
)

// Params describes a cylinder. Lengths are in millimetres, heights measured
// from the floor the cylinder stands on.
type Params struct {
	CapacityL           float64 // water the cylinder holds, litres
	InnerDiameterMM     float64 // inside diameter of the straight wall
	DomeDepthMM         float64 // depth of each spherical-cap dome (top and bottom)
	WaterBottomHeightMM float64 // height of the inside of the bottom dome's apex
}

// tuning is how the cylinder is modelled, as opposed to what it is.
type tuning struct {
	// sliceMM: the thickness of each integration slice. 1 mm is
	// avail.py's, so the two agree to rounding (internal/estimate's parity
	// test); finer changes nothing that matters, coarser loses accuracy in
	// the domes.
	sliceMM float64
}

var defaultTuning = tuning{sliceMM: 1}

// Tuning is the tuning by name, as /api/v1/model shows it.
func Tuning() map[string]any { return map[string]any{"slice_mm": defaultTuning.sliceMM} }

func finitePositive(name string, x float64) error {
	if math.IsNaN(x) || math.IsInf(x, 0) || x <= 0 {
		return fmt.Errorf("cylinder: %s must be a finite number above 0, got %v", name, x)
	}
	return nil
}

// Validate reports the first problem with p, or nil.
func (p Params) Validate() error { return p.validate(defaultTuning) }

func (p Params) validate(tu tuning) error {
	if err := errors.Join(
		finitePositive("capacity", p.CapacityL),
		finitePositive("inner diameter", p.InnerDiameterMM),
		finitePositive("dome depth", p.DomeDepthMM),
	); err != nil {
		return err
	}
	if math.IsNaN(p.WaterBottomHeightMM) || math.IsInf(p.WaterBottomHeightMM, 0) || p.WaterBottomHeightMM < 0 {
		return fmt.Errorf("cylinder: the water bottom height must be a finite number at or above 0, got %v", p.WaterBottomHeightMM)
	}
	if p.DomeDepthMM > p.InnerDiameterMM/2 {
		return fmt.Errorf("cylinder: dome depth %v mm is deeper than a hemisphere (radius %v mm)",
			p.DomeDepthMM, p.InnerDiameterMM/2)
	}
	// avail.py integrates each dome over int(depth) whole 1 mm slices; a
	// depth that isn't a whole number of slices would silently lose the
	// remainder, so it is refused rather than guessed at.
	if _, ok := p.domeSlices(tu.sliceMM); !ok {
		return fmt.Errorf("cylinder: dome depth %v mm must be a whole number of %v mm slices", p.DomeDepthMM, tu.sliceMM)
	}
	if g := p.geometry(tu.sliceMM); g.straightMM <= 0 {
		return fmt.Errorf("cylinder: capacity %v L is no more than the two domes hold (%v L)", p.CapacityL, 2*g.domeL)
	}
	return nil
}

// Slice is one horizontal layer of water: its centre height and the litres
// it holds.
type Slice struct {
	HeightMM float64
	Litres   float64
}

// Summary is the cylinder model as avail.py --geometry prints it.
type Summary struct {
	DomeL       float64 // litres in each dome
	StraightMM  float64 // length of the straight wall, solved to hold CapacityL
	LitresPerCM float64 // litres per cm of straight wall
	BottomMM    float64 // bottom of the water (WaterBottomHeightMM)
	TopMM       float64 // top of the water
	TotalL      float64 // litres summed over the slices (CapacityL to rounding)
}

// Shape is a validated, sliced cylinder. It is immutable.
type Shape struct {
	p       Params
	sliceMM float64
	g       geometry
	slices  []Slice
	totalL  float64
}

type geometry struct {
	a, rSph, domeL, cylAreaMM2, straightMM, zCyl0, zCyl1, zTop float64
}

// domeSlices is how many whole slices a dome's depth makes, and whether it
// is a whole number: up to floating-point error (42 / 0.7 is
// 60.00000000000001, 66 / 1.1 is 59.99999999999999), so it rounds rather
// than truncating, which would drop the dome's widest slice.
func (p Params) domeSlices(sliceMM float64) (int, bool) {
	q := p.DomeDepthMM / sliceMM
	n := math.Round(q)
	return int(n), math.Abs(q-n) <= 1e-9*math.Max(1, n)
}

// capArea is the section area (mm²) at depth y into a dome, 0 at its apex.
// float64() stops the compiler fusing the multiply-add (it may on arm64),
// which keeps the result bit-for-bit with avail.py.
func capArea(rSph, y float64) float64 {
	return math.Pi * (float64(2*rSph*y) - float64(y*y))
}

func (p Params) geometry(sliceMM float64) geometry {
	var g geometry
	g.a = p.InnerDiameterMM / 2
	g.rSph = (g.a*g.a + p.DomeDepthMM*p.DomeDepthMM) / (2 * p.DomeDepthMM)
	n, _ := p.domeSlices(sliceMM)
	for i := range n {
		y := (float64(i) + 0.5) * sliceMM
		g.domeL += float64(capArea(g.rSph, y) * sliceMM)
	}
	g.domeL /= 1e6
	g.cylAreaMM2 = math.Pi * g.a * g.a
	g.straightMM = (p.CapacityL - 2*g.domeL) * 1e6 / g.cylAreaMM2
	g.zCyl0 = p.WaterBottomHeightMM + p.DomeDepthMM
	g.zCyl1 = g.zCyl0 + g.straightMM
	g.zTop = g.zCyl1 + p.DomeDepthMM
	return g
}

func (v *Shape) area(z float64) float64 {
	g := v.g
	switch {
	case z < v.p.WaterBottomHeightMM || z > g.zTop:
		return 0
	case z < g.zCyl0:
		return capArea(g.rSph, z-v.p.WaterBottomHeightMM)
	case z <= g.zCyl1:
		return g.cylAreaMM2
	default:
		return capArea(g.rSph, g.zTop-z)
	}
}

// New validates p and slices the cylinder. Slices run from the slice holding
// WaterBottomHeightMM to the slice holding the top of the water, each tuning.sliceMM
// thick, with the area taken at the slice's centre (as avail.py does).
func New(p Params) (*Shape, error) { return newVessel(p, defaultTuning) }

func newVessel(p Params, tu tuning) (*Shape, error) {
	if err := p.validate(tu); err != nil {
		return nil, err
	}
	sl := tu.sliceMM
	v := &Shape{p: p, sliceMM: sl, g: p.geometry(sl)}
	lo := int(math.Floor(p.WaterBottomHeightMM / sl))
	hi := int(math.Floor(v.g.zTop / sl))
	v.slices = make([]Slice, 0, hi-lo+1)
	for i := lo; i <= hi; i++ {
		z := (float64(i) + 0.5) * sl
		s := Slice{HeightMM: z, Litres: v.area(z) * sl / 1e6}
		v.slices = append(v.slices, s)
		v.totalL += s.Litres
	}
	return v, nil
}

// Params returns the parameters the cylinder was built from.
func (v *Shape) Params() Params { return v.p }

// SliceMM is the thickness of the cylinder's slices.
func (v *Shape) SliceMM() float64 { return v.sliceMM }

// Summary returns the cylinder model's headline figures.
func (v *Shape) Summary() Summary {
	return Summary{
		DomeL:       v.g.domeL,
		StraightMM:  v.g.straightMM,
		LitresPerCM: v.g.cylAreaMM2 / 1e5,
		BottomMM:    v.p.WaterBottomHeightMM,
		TopMM:       v.g.zTop,
		TotalL:      v.totalL,
	}
}

// Slices returns a copy of the slices, bottom first.
func (v *Shape) Slices() []Slice {
	return append([]Slice(nil), v.slices...)
}

// Each calls f for every slice, bottom first, without copying them.
func (v *Shape) Each(f func(Slice)) {
	for _, s := range v.slices {
		f(s)
	}
}

// LitresBetween sums the slices whose centre is in [loMM, hiMM).
func (v *Shape) LitresBetween(loMM, hiMM float64) float64 {
	var l float64
	for _, s := range v.slices {
		if loMM <= s.HeightMM && s.HeightMM < hiMM {
			l += s.Litres
		}
	}
	return l
}
