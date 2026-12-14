package behaviour

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"time"

	"github.com/sweeney/washhouse/internal/cylinder"
	"github.com/sweeney/washhouse/internal/draw"
	"github.com/sweeney/washhouse/internal/estimate"
	"github.com/sweeney/washhouse/internal/profile"
)

// deviceID is engine.Config's rule: a device id is a topic segment.
var deviceID = regexp.MustCompile(`^[a-z0-9_-]+$`)

// check reports each refused value by its key path in the document, the
// names the operator edits. It mirrors the core packages' rules for the
// values they take from the document, which still run after it (Engine),
// so it never accepts what they refuse; it only names the key.
func (fc Config) check() error {
	var errs []error
	add := func(path, format string, a ...any) {
		errs = append(errs, fmt.Errorf("%s: "+format, append([]any{path}, a...)...))
	}
	finite := func(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }
	above0 := func(path string, x float64) {
		if !finite(x) || !(x > 0) {
			add(path, "%v must be a finite number above 0", x)
		}
	}
	atLeast0 := func(path string, x float64) {
		if !finite(x) || x < 0 {
			add(path, "%v must be a finite number at or above 0", x)
		}
	}

	if fc.MeterDeviceID == "" {
		add("meter_device_id", "must be set")
	}
	if mix := estimate.Tuning()["mix_c"].(float64); !(mix > fc.ColdFeedC) {
		add("cold_feed_c", "%v °C must be below the mixed temperature, %v °C", fc.ColdFeedC, mix)
	}
	atLeast0("low_hot_water_litres", fc.LowHotWaterLitres)
	atLeast0("low_hot_water_clear_margin_litres", fc.LowHotWaterClearMarginLitres)

	cy := fc.Cylinder
	n := len(errs)
	above0("cylinder.capacity_litres", cy.CapacityLitres)
	above0("cylinder.inner_diameter_mm", cy.InnerDiameterMM)
	above0("cylinder.dome_depth_mm", cy.DomeDepthMM)
	atLeast0("cylinder.water_bottom_height_mm", cy.WaterBottomHeightMM)
	if len(errs) == n {
		p := cylinder.Params{CapacityL: cy.CapacityLitres, InnerDiameterMM: cy.InnerDiameterMM,
			DomeDepthMM: cy.DomeDepthMM, WaterBottomHeightMM: cy.WaterBottomHeightMM}
		if err := p.Validate(); err != nil {
			add("cylinder.capacity_litres, cylinder.inner_diameter_mm, cylinder.dome_depth_mm", "%v", err)
		}
	}
	if cy.ColdInletHeightMM < 0 || !(cy.HotOutletHeightMM > cy.ColdInletHeightMM) {
		add("cylinder.cold_inlet_height_mm, cylinder.hot_outlet_height_mm",
			"the drawable band %v–%v mm must start at or above 0 and end above its start", cy.ColdInletHeightMM, cy.HotOutletHeightMM)
	}

	k := fc.DrawKinds
	above0("draw_kinds.bath_min_flow_l_per_min", k.BathMinFlowLPerMin)
	above0("draw_kinds.bath_min_litres", k.BathMinLitres)
	above0("draw_kinds.shower_min_litres", k.ShowerMinLitres)
	if k.ShowerMinDuration <= 0 {
		add("draw_kinds.shower_min_duration", "%v must be above 0", time.Duration(k.ShowerMinDuration))
	}
	above0("draw_kinds.shower_min_flow_l_per_min", k.ShowerMinFlowLPerMin)

	if len(fc.Tanks) == 0 {
		add("tanks", "no tanks")
	}
	var ids []string
	sum := 0.0
	for i, t := range fc.Tanks {
		at := func(key string) string { return fmt.Sprintf("tanks[%d].%s", i, key) }
		switch {
		case t.DeviceID == "":
			add(at("device_id"), "must be set")
		case !deviceID.MatchString(t.DeviceID):
			add(at("device_id"), "%q must match [a-z0-9_-]+, since it is a topic segment", t.DeviceID)
		case slices.Contains(ids, t.DeviceID):
			add(at("device_id"), "%q is another tank's", t.DeviceID)
		}
		ids = append(ids, t.DeviceID)
		above0(at("starting_heat_loss_w_per_k"), t.StartingHeatLossWPerK)
		if !(t.StartingOutletUnderread >= 0 && t.StartingOutletUnderread < 1) {
			add(at("starting_outlet_underread"), "%v must be in [0, 1)", t.StartingOutletUnderread)
		}
		if !(t.NominalDrawShare >= 0 && t.NominalDrawShare <= 1) {
			add(at("nominal_draw_share"), "%v must be in [0, 1]", t.NominalDrawShare)
		}
		sum += t.NominalDrawShare
		var pos []string
		for j, p := range t.Probes {
			pat := func(key string) string { return fmt.Sprintf("tanks[%d].probes[%d].%s", i, j, key) }
			switch {
			case p.Position == "":
				add(pat("position"), "must be set")
			case slices.Contains(pos, p.Position):
				add(pat("position"), "%q is another probe's in this tank", p.Position)
			}
			pos = append(pos, p.Position)
			if !profile.Role(p.Role).Valid() {
				add(pat("role"), "%q must be inlet, outlet, return or bulk", p.Role)
			}
			atLeast0(pat("height_mm"), p.HeightMM)
		}
		for _, g := range draw.Gaps() {
			lo, hi := slices.Index(pos, g.Low), slices.Index(pos, g.High)
			for _, x := range []struct {
				pos string
				j   int
			}{{g.Low, lo}, {g.High, hi}} {
				if x.j < 0 {
					add(at("probes"), "no %q probe: the cold-layer check reads every tank's %s and %s probes", x.pos, g.Low, g.High)
				}
			}
			if lo >= 0 && hi >= 0 {
				l, h := t.Probes[lo].HeightMM, t.Probes[hi].HeightMM
				if l > 0 && h > 0 && !(l < h) {
					add(fmt.Sprintf("tanks[%d].probes[%d].height_mm", i, lo),
						"%q (%v mm) must be below %q (%v mm): they are the cold-layer check's gap probes", g.Low, l, g.High, h)
				}
			}
		}
	}
	if len(fc.Tanks) > 0 && math.Abs(sum-1) > 1e-9 {
		add("tanks[].nominal_draw_share", "the tanks' shares sum to %v, not 1", sum)
	}
	return errors.Join(errs...)
}
