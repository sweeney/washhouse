package thermal

import (
	"testing"
	"time"

	"github.com/sweeney/common/wire/tanktemp"
	"github.com/sweeney/washhouse/internal/cylinder"
	"github.com/sweeney/washhouse/internal/estimate"
	"github.com/sweeney/washhouse/internal/meter"
	"github.com/sweeney/washhouse/internal/profile"
	"github.com/sweeney/washhouse/internal/tank"
)

const (
	left  = "hot_water_cylinder_left"
	right = "hot_water_cylinder_right"
)

// planConfig is what the tests run with: the house's two tanks (priors
// left 4 W/K and right 17 W/K, HOT-WATER-SYSTEM.md §3) and the default
// tuning, but for RoomStale: these tests were written against 40 min,
// when the boiler-room sensor reported about every 15 minutes.
func planConfig() settings {
	tu := defaultTuning
	tu.RoomStale = 40 * time.Minute
	return settings{
		Config: Config{Tanks: []TankConfig{
			{DeviceID: left, StartingHeatLossWPerK: 4},
			{DeviceID: right, StartingHeatLossWPerK: 17},
		}},
		tuning: tu,
	}
}

// meterConfig is internal/meter's plan config (its helpers_test.go).
func meterConfig() meter.Config {
	return meter.Config{
		DeviceID:             "hot_water_meter",
		BathMinFlowLPerMin:   10,
		BathMinLitres:        20,
		ShowerMinLitres:      20,
		ShowerMinDuration:    180 * time.Second,
		ShowerMinFlowLPerMin: 3,
	}
}

// testEstimator is avail.py's STI 210 vessel, drawable from the cold inlet
// to the hot outlet.
func testEstimator(t testing.TB) *estimate.Estimator {
	t.Helper()
	v, err := cylinder.New(cylinder.Params{CapacityL: 200, InnerDiameterMM: 460, DomeDepthMM: 60, WaterBottomHeightMM: 150})
	if err != nil {
		t.Fatal(err)
	}
	e, err := estimate.New(v, estimate.Config{ColdFeedC: 10, DrawFromMM: 281, DrawToMM: 1412})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// houseTanks is internal/tank's fixture layout: five probes each at the same
// heights; the right tank's upper probe is on the secondary return.
func houseTanks() map[string]tank.Config {
	probes := func(upper profile.Role) []tank.ProbeConfig {
		return []tank.ProbeConfig{
			{Position: "bottom", Role: profile.RoleInlet, HeightMM: 265},
			{Position: "lower", Role: profile.RoleBulk, HeightMM: 400},
			{Position: "middle", Role: profile.RoleBulk, HeightMM: 825},
			{Position: "upper", Role: upper, HeightMM: 945},
			{Position: "top", Role: profile.RoleOutlet, HeightMM: 1215},
		}
	}
	return map[string]tank.Config{
		left:  {DeviceID: left, Probes: probes(profile.RoleBulk)},
		right: {DeviceID: right, Probes: probes(profile.RoleReturn)},
	}
}

func houseTankers(t testing.TB) map[string]*tank.Tank {
	t.Helper()
	est := testEstimator(t)
	out := map[string]*tank.Tank{}
	for id, c := range houseTanks() {
		tk, err := tank.New(c, est)
		if err != nil {
			t.Fatal(err)
		}
		out[id] = tk
	}
	return out
}

func newTracker(t testing.TB, cfg settings) *Tracker {
	t.Helper()
	tr, err := newWithTuning(cfg, testEstimator(t))
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

var t0 = time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)

// kwhPerK is the STI 210's 200 L heat capacity: a uniform tank stores this
// much more per kelvin.
const kwhPerK = 200 * 4.186 / 3600

// synth makes sweeps of uniform tanks: every probe at the same temperature,
// so E = kwhPerK × (T − 10) and dE/dt is exactly the temperature's slope.
type synth struct {
	t     testing.TB
	tanks map[string]*tank.Tank
}

func newSynth(t testing.TB) *synth { return &synth{t: t, tanks: houseTankers(t)} }

// sweep is a uniform tank id at tempC at time at. A nil probe in failed
// marks those positions (0 bottom … 4 top) as failed reads.
func (s *synth) sweep(id string, at time.Time, tempC float64, failed ...int) tank.Sweep {
	s.t.Helper()
	temps := []float64{tempC, tempC, tempC, tempC, tempC}
	return s.sweepT(id, at, temps, failed...)
}

// sweepT is tank id at at with each probe's temperature, bottom first.
func (s *synth) sweepT(id string, at time.Time, temps []float64, failed ...int) tank.Sweep {
	s.t.Helper()
	pos := []string{"bottom", "lower", "middle", "upper", "top"}
	hts := []int{265, 400, 825, 945, 1215}
	st := tanktemp.State{DeviceID: id, Timestamp: at, ClockSynced: true}
	for k, p := range pos {
		h := hts[k]
		v := temps[k]
		sn := tanktemp.Sensor{Position: p, Order: k + 1, HeightMM: &h, TempC: &v, RawC: &v}
		for _, f := range failed {
			if f == k {
				e := "crc_mismatch"
				sn.TempC, sn.RawC, sn.Error = nil, nil, &e
			}
		}
		st.Sensors = append(st.Sensors, sn)
	}
	sw, err := s.tanks[id].Sweep(st)
	if err != nil {
		s.t.Fatal(err)
	}
	return sw
}

// ramp feeds tank id sweeps every step from start for d, its temperature
// starting at fromC and rising at kw (kW, so kw/kwhPerK K per hour), and
// returns the events and the temperature at the end.
func (s *synth) ramp(tr *Tracker, id string, start time.Time, d, step time.Duration, fromC, kw float64) ([]Event, float64) {
	s.t.Helper()
	var ev []Event
	c := fromC
	for at := start; at.Before(start.Add(d)); at = at.Add(step) {
		c = fromC + kw/kwhPerK*at.Sub(start).Hours()
		e, err := tr.Sweep(s.sweep(id, at, c))
		if err != nil {
			s.t.Fatal(err)
		}
		ev = append(ev, e...)
	}
	return ev, c
}

func ofType(ev []Event, ty EventType) []Event {
	var out []Event
	for _, e := range ev {
		if e.Type == ty {
			out = append(out, e)
		}
	}
	return out
}

func mustStatus(t testing.TB, tr *Tracker, id string) Status {
	t.Helper()
	st, ok := tr.Tank(id)
	if !ok {
		t.Fatalf("no status for %s", id)
	}
	return st
}
