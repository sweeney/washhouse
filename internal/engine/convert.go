package engine

import (
	"github.com/sweeney/common/wire/tanktemp"
	"github.com/sweeney/washhouse/internal/draw"
	"github.com/sweeney/washhouse/internal/meter"
	"github.com/sweeney/washhouse/internal/thermal"
)

// The core packages' results as the engine's events and State.

// errorsOf counts tanktemp's error codes in st (empty, never nil).
func errorsOf(st tanktemp.State) map[string]int {
	out := map[string]int{}
	for _, s := range st.Sensors {
		if s.Error != nil {
			out[*s.Error]++
		}
	}
	return out
}

// usable counts the readings in st the model could use.
func usable(st tanktemp.State, trustSuspect bool) int {
	n := 0
	for _, s := range st.Sensors {
		if s.TempC != nil && (s.Suspect == nil || trustSuspect) {
			n++
		}
	}
	return n
}

func activeOf(d meter.Draw) *ActiveDraw {
	return &ActiveDraw{DrawID: d.ID, StartedAt: d.Start, LastLitreAt: d.End, LitresSoFar: d.Litres,
		FlowLPerMin: d.FlowLPerMin, Kind: d.Kind}
}

func flowOf(f meter.ContinuousFlow) Flow {
	return Flow{Since: f.Since, Last: f.Last, Litres: f.Litres, FlowLPerMin: f.FlowLPerMin}
}

func sourceOf(s thermal.Source) *thermal.Source {
	if s == thermal.SourceNone {
		return nil
	}
	return &s
}

func endedOf(d meter.Draw) DrawEnded {
	return DrawEnded{
		DrawID: d.ID, StartedAt: d.Start, EndedAt: d.End, DurationS: d.Duration.Seconds(),
		Litres: d.Litres, VolumeKind: "metered", FlowLPerMin: d.FlowLPerMin, Kind: d.Kind, From: d.From, To: d.To,
	}
}

func balancedOf(a draw.Attribution) DrawBalanced {
	out := DrawBalanced{
		DrawID: a.Draw.ID, EndedAt: a.Draw.End,
		OutletPeakC: a.OutletC, InletDropC: a.InletDropC, EnergyKWh: a.EnergyKWh,
		HeatBalanceL: a.HeatBalanceL, HeatBalanceReliable: a.Reliable, Reasons: a.Reasons,
		MaskedByReheat: a.MaskedByReheat,
	}
	for _, t := range a.Tanks {
		out.Tanks = append(out.Tanks, TankShare{DeviceID: t.DeviceID, Share: t.Share, Litres: t.Litres,
			OutletPeakC: t.OutletPeakC, InletDropC: t.InletDropC})
	}
	return out
}

func (e *Engine) thermalEvents(out []Event, ev []thermal.Event) []Event {
	for _, x := range ev {
		te := &TankEvent{DeviceID: x.DeviceID, State: x.State, Prev: x.Prev, Source: sourceOf(x.Source), PowerKW: x.PowerKW}
		out = append(out, Event{Type: EventType(x.Type), At: x.At, Tank: te})
	}
	return out
}
