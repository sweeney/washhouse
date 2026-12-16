package engine

import (
	"fmt"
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

// What package draw's tuning makes of a draw, as these tests read it: a
// draw ends once every tank has a sweep a minute after its last litre,
// waiting up to two minutes past that (ShareSweepDelay + MaxSweepGap); below
// 20 L its heat balance is unreliable (MinReliableLitres).
const (
	shareWait         = 3 * time.Minute
	minReliableLitres = 20
)

// planConfig is the plan's values, copied from the other packages' test
// helpers (each says where its values come from):
//   - Meter: internal/meter's planConfig.
//   - Cylinder and Estimate: internal/thermal's testEstimator (avail.py's
//     STI 210, drawable from the cold inlet to the hot outlet).
//   - Tanks: internal/tank's houseTanks.
//   - Tanks' starting heat loss: internal/thermal's planConfig.
//   - NominalDrawShare 0.11 left, 0.89 right: the right tank's share of the
//     50 L layered shower, from the balance sweep (internal/draw's
//     TestFixtureShowerLayered: 0.893; the 12 L evening tap reads 0.902),
//     the only unmasked multi-litre draws with a clean before sweep.
//   - LowHotWaterLitres 60: this package's choice, from the explainer's
//     simulation (docs/washhouse-explainer.html, low_hot_water under 60 L
//     of usable_l40_low); provisional, for the owner.
//     LowHotWaterClearMarginLitres 10: this package's choice, about one
//     sweep-to-sweep wobble of a tank in a draw's first minutes, several
//     times over.
//   - BoilerHeartbeat 15 min: boiler-sensor's heartbeat_ms (900000) in
//     its wire-contract test and the fixtures' spacing; the fixtures strip
//     the config block that carries it. BoilerMissedHeartbeats 2.5:
//     tanktemp's review of PR #2.
//   - RecentDraws 50: this package's choice; a day is a few dozen draws.
//   - TankFaultAfter 5 min, TankRestoreAfter 2 min: sweeney/washhouse#17
//     (a blip of a few failed sweeps is no loss; a restore must hold).
//   - ColdOnK 3, ColdMarginK 2: sweeney/washhouse#25, provisional until a
//     tank has been seen at room temperature. ColdRoomTau 12 h:
//     tanktemp's review of #25 (the boiler room swings 5 K at p90 within
//     3 h; a tank answers it over about two days).
func planConfig() settings {
	probes := func(upper profile.Role) []tank.ProbeConfig {
		return []tank.ProbeConfig{
			{Position: "bottom", Role: profile.RoleInlet, HeightMM: 265},
			{Position: "lower", Role: profile.RoleBulk, HeightMM: 400},
			{Position: "middle", Role: profile.RoleBulk, HeightMM: 825},
			{Position: "upper", Role: upper, HeightMM: 945},
			{Position: "top", Role: profile.RoleOutlet, HeightMM: 1215},
		}
	}
	return settings{Config: Config{
		Meter: meter.Config{
			DeviceID:             "hot_water_meter",
			BathMinFlowLPerMin:   10,
			BathMinLitres:        20,
			ShowerMinLitres:      20,
			ShowerMinDuration:    180 * time.Second,
			ShowerMinFlowLPerMin: 3,
		},
		Cylinder: cylinder.Params{CapacityL: 200, InnerDiameterMM: 460, DomeDepthMM: 60, WaterBottomHeightMM: 150},
		Estimate: estimate.Config{ColdFeedC: 10, DrawFromMM: 281, DrawToMM: 1412},
		Tanks: []TankConfig{
			{Config: tank.Config{DeviceID: left, Probes: probes(profile.RoleBulk), StartingOutletUnderread: 0.16},
				StartingHeatLossWPerK: 4, NominalDrawShare: 0.11},
			{Config: tank.Config{DeviceID: right, Probes: probes(profile.RoleReturn), StartingOutletUnderread: 0.17},
				StartingHeatLossWPerK: 17, NominalDrawShare: 0.89},
		},
		LowHotWaterLitres:            60,
		LowHotWaterClearMarginLitres: 10,
	}, tuning: tuning{
		BoilerHeartbeat:        15 * time.Minute,
		BoilerMissedHeartbeats: 2.5,
		RecentDraws:            50,
		TankFaultAfter:         5 * time.Minute,
		TankRestoreAfter:       2 * time.Minute,
		ColdOnK:                3,
		ColdMarginK:            2,
		ColdRoomTau:            12 * time.Hour,
	}}
}

func newEngine(t testing.TB, cfg settings) *Engine {
	t.Helper()
	e, err := newWithTuning(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

var t0 = time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)

// sweep is a tanktemp state of tank id at at with each probe's
// temperature, bottom first; a nil temperature is a failed read.
func sweep(id string, at time.Time, temps ...*float64) tanktemp.State {
	pos := []string{"bottom", "lower", "middle", "upper", "top"}
	hts := []int{265, 400, 825, 945, 1215}
	st := tanktemp.State{DeviceID: id, Timestamp: at, ClockSynced: true, SweepMS: 900}
	for k, p := range pos {
		h := hts[k]
		sn := tanktemp.Sensor{Position: p, Order: k + 1, HeightMM: &h, TempC: temps[k], RawC: temps[k]}
		if temps[k] == nil {
			e := "crc_mismatch"
			sn.Error = &e
		}
		st.Sensors = append(st.Sensors, sn)
	}
	return st
}

// uniform is tank id at at with every probe at c.
func uniform(id string, at time.Time, c float64) tanktemp.State {
	return sweep(id, at, &c, &c, &c, &c, &c)
}

func f(x float64) *float64 { return &x }

func ofType(ev []Event, ty EventType) []Event {
	var out []Event
	for _, e := range ev {
		if e.Type == ty {
			out = append(out, e)
		}
	}
	return out
}

func fm(p *float64, format string) string {
	if p == nil {
		return "nil"
	}
	return fmt.Sprintf(format, *p)
}
