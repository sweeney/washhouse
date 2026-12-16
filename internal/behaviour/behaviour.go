// Package behaviour is washhouse's behaviour config: the document that
// gives the facts about the house (the cylinders, their probes, the
// meter, the room sensor) and the owner's choices (what makes a bath or a
// shower, when hot water is low). How the service judges them is tuning,
// in each package's code. washreplay reads the document from a file; the
// service reads it from its namespace in the config service
// (remote_config.namespace).
//
// It is decoded strictly: every key is required, unknown keys and
// duplicate keys (ignoring case) are refused, and a duration is a Go
// duration string ("60s").
package behaviour

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/sweeney/washhouse/internal/cylinder"
	"github.com/sweeney/washhouse/internal/engine"
	"github.com/sweeney/washhouse/internal/estimate"
	"github.com/sweeney/washhouse/internal/meter"
	"github.com/sweeney/washhouse/internal/profile"
	"github.com/sweeney/washhouse/internal/tank"
)

// Config is the behaviour document (JSON): the facts about this house and
// the owner's choices. Each value is given once; Engine turns it into
// what the engine runs with.
type Config struct {
	// RoomTemperatureTopic: the boiler-room temperature sensor's topic.
	// The cylinders' heat loss is learnt against it; "" means no room
	// sensor, and the heat loss is never learnt. Use statehouse's device
	// topic: it is retained, so the reading is there at once after a
	// restart, and dated by the sensor's last report. Checked when the
	// service starts: no MQTT wildcard, no leading or trailing "/", and
	// none of washhouse's own topics.
	RoomTemperatureTopic string `json:"room_temperature_topic"`
	// MeterDeviceID: the hot-water meter's device_id, as tanktemp reports
	// it. Any other meter's messages are refused, never added in.
	MeterDeviceID string `json:"meter_device_id"`
	// ColdFeedC: the mains water's temperature. Stored heat and usable hot
	// water are counted above it, and each litre drawn is costed from it.
	ColdFeedC float64 `json:"cold_feed_c"`
	// LowHotWaterLitres and LowHotWaterClearMarginLitres: low_hot_water
	// sets when the litres of 40 °C water you can plan on (usable_l40_low)
	// fall below LowHotWaterLitres, and clears when they rise above it plus
	// the margin, so it doesn't flicker near the line. Both at or above 0.
	LowHotWaterLitres            float64 `json:"low_hot_water_litres"`
	LowHotWaterClearMarginLitres float64 `json:"low_hot_water_clear_margin_litres"`
	// Cylinder: the shape of one cylinder (the house's are the same model).
	Cylinder cylinderFile `json:"cylinder"`
	// DrawKinds: what makes a draw a bath or a shower; anything else is a
	// tap.
	DrawKinds drawKindsFile `json:"draw_kinds"`
	// Tanks: the cylinders, in the order every report lists them.
	Tanks []tankFile `json:"tanks"`
}

// cylinderFile is one cylinder's shape. Heights are above the floor the
// cylinder stands on, the same zero as the probes' height_mm.
type cylinderFile struct {
	// CapacityLitres: the rated capacity, full. The straight wall's length
	// is worked out from it.
	CapacityLitres float64 `json:"capacity_litres"`
	// InnerDiameterMM: the inside width of the straight wall.
	InnerDiameterMM float64 `json:"inner_diameter_mm"`
	// DomeDepthMM: how deep the dished ends are, top and bottom; at most a
	// hemisphere, and a whole number of millimetres.
	DomeDepthMM float64 `json:"dome_depth_mm"`
	// WaterBottomHeightMM: the height of the inside bottom of the bottom
	// dome.
	WaterBottomHeightMM float64 `json:"water_bottom_height_mm"`
	// ColdInletHeightMM and HotOutletHeightMM: the drawable band. Water
	// below the cold inlet is never pushed out; the hot outlet takes water
	// from the top of the dome, through its internal pipe.
	ColdInletHeightMM float64 `json:"cold_inlet_height_mm"`
	HotOutletHeightMM float64 `json:"hot_outlet_height_mm"`
}

// drawKindsFile is the owner's line between a tap, a shower and a bath.
// A draw is a bath when it flows at least BathMinFlowLPerMin (median rate)
// and is at least BathMinLitres; else a shower when it is at least
// ShowerMinLitres, lasts at least ShowerMinDuration and flows at least
// ShowerMinFlowLPerMin, so a tap left dribbling isn't a long shower. All
// above 0.
type drawKindsFile struct {
	BathMinFlowLPerMin   float64  `json:"bath_min_flow_l_per_min"`
	BathMinLitres        float64  `json:"bath_min_litres"`
	ShowerMinLitres      float64  `json:"shower_min_litres"`
	ShowerMinDuration    duration `json:"shower_min_duration"`
	ShowerMinFlowLPerMin float64  `json:"shower_min_flow_l_per_min"`
}

type tankFile struct {
	// DeviceID: the cylinder's device_id as tanktemp reports it; a segment
	// of the topic washhouse publishes its state on, so [a-z0-9_-]+, and
	// unique.
	DeviceID string `json:"device_id"`
	// StartingHeatLossWPerK: a first guess at how fast the cylinder loses
	// heat, in watts per kelvin above the room; learnt from quiet cooling.
	StartingHeatLossWPerK float64 `json:"starting_heat_loss_w_per_k"`
	// StartingOutletUnderread: how low the hot-outlet probe reads at rest
	// (its pipe sinks heat), as a fraction of the way from the water down
	// to the cold feed, until one is learnt from draws; in [0, 1).
	StartingOutletUnderread float64 `json:"starting_outlet_underread"`
	// NominalDrawShare: the usual share of each litre drawn that comes from
	// this cylinder through the shared outlet; the tanks' sum to 1. Only a
	// fallback, when reheating hides the measured shares.
	NominalDrawShare float64 `json:"nominal_draw_share"`
	// Probes: where each probe is and what it sits on. Every position
	// tanktemp reports must be here, or that tank's sweeps are refused: add
	// a probe here before tanktemp reports it. Each tank needs a lower and
	// a middle probe (the cold-layer check reads them).
	Probes []probeFile `json:"probes"`
}

type probeFile struct {
	// Position: tanktemp's name for the probe (bottom, lower, middle,
	// upper, top); unique in the tank.
	Position string `json:"position"`
	// Role: what the probe sits on: inlet (the cold feed), outlet (the hot
	// outlet, reading low at rest), return (a secondary return), or bulk.
	Role string `json:"role"`
	// HeightMM: the probe's height, used when tanktemp's message gives
	// none; 0 means no fallback.
	HeightMM float64 `json:"height_mm"`
}

// duration is a time.Duration written as a Go duration string.
type duration time.Duration

func (d *duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("a duration must be a string such as \"60s\", got %s", b)
	}
	x, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	*d = duration(x)
	return nil
}

// Load decodes a behaviour document strictly and builds the engine's
// config from it, validated.
func Load(r io.Reader) (Config, engine.Config, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return Config{}, engine.Config{}, err
	}
	fc, err := decodeStrict(b)
	if err != nil {
		return Config{}, engine.Config{}, fmt.Errorf("config: %w", err)
	}
	if err := fc.check(); err != nil {
		return Config{}, engine.Config{}, fmt.Errorf("config: %w", err)
	}
	ec, err := fc.Engine()
	if err != nil {
		return Config{}, engine.Config{}, fmt.Errorf("config: %w", err)
	}
	return fc, ec, nil
}

func decodeStrict(b []byte) (Config, error) {
	var generic any
	dec := json.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(&generic); err != nil {
		return Config{}, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return Config{}, errors.New("data after the config object")
	}
	if err := noDuplicates(json.NewDecoder(bytes.NewReader(b)), ""); err != nil {
		return Config{}, err
	}
	if err := present(reflect.TypeOf(Config{}), generic, ""); err != nil {
		return Config{}, err
	}
	var fc Config
	dec = json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&fc); err != nil {
		return Config{}, err
	}
	return fc, nil
}

// noDuplicates walks one JSON value from dec and refuses an object with
// two keys equal ignoring case (encoding/json would take the last).
func noDuplicates(dec *json.Decoder, path string) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	switch tok {
	case json.Delim('{'):
		seen := map[string]bool{}
		for dec.More() {
			k, err := dec.Token()
			if err != nil {
				return err
			}
			key := k.(string)
			if seen[strings.ToLower(key)] {
				return fmt.Errorf("duplicate key %q", join(path, key))
			}
			seen[strings.ToLower(key)] = true
			if err := noDuplicates(dec, join(path, key)); err != nil {
				return err
			}
		}
		_, err = dec.Token() // }
		return err
	case json.Delim('['):
		for i := 0; dec.More(); i++ {
			if err := noDuplicates(dec, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
		_, err = dec.Token() // ]
		return err
	}
	return nil
}

func join(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// present checks that v, decoded generically, has exactly the keys t's JSON
// tags name (spelt exactly), none of them null, and durations that parse,
// down through nested structs and slices of them.
func present(t reflect.Type, v any, path string) error {
	if t == reflect.TypeOf(duration(0)) {
		s, ok := v.(string)
		if !ok {
			return fmt.Errorf("%s: a duration must be a string such as \"60s\"", path)
		}
		if _, err := time.ParseDuration(s); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		return nil
	}
	switch t.Kind() {
	case reflect.Struct:
		m, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: want an object", orTop(path))
		}
		known := map[string]bool{}
		for i := 0; i < t.NumField(); i++ {
			known[strings.Split(t.Field(i).Tag.Get("json"), ",")[0]] = true
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if !known[k] {
				return fmt.Errorf("unknown key %q", join(path, k))
			}
		}
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			key := strings.Split(f.Tag.Get("json"), ",")[0]
			x, ok := m[key]
			if !ok {
				return fmt.Errorf("missing key %q", join(path, key))
			}
			if x == nil {
				return fmt.Errorf("%s is null", join(path, key))
			}
			if err := present(f.Type, x, join(path, key)); err != nil {
				return err
			}
		}
	case reflect.Slice:
		xs, ok := v.([]any)
		if !ok {
			return fmt.Errorf("%s: want a list", path)
		}
		for i, x := range xs {
			if x == nil {
				return fmt.Errorf("%s[%d] is null", path, i)
			}
			if err := present(t.Elem(), x, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	}
	return nil
}

func orTop(path string) string {
	if path == "" {
		return "the config"
	}
	return path
}

// engine builds and validates the engine's config.
func (fc Config) Engine() (engine.Config, error) {
	cy, k := fc.Cylinder, fc.DrawKinds
	c := engine.Config{
		Meter: meter.Config{
			DeviceID:             fc.MeterDeviceID,
			BathMinFlowLPerMin:   k.BathMinFlowLPerMin,
			BathMinLitres:        k.BathMinLitres,
			ShowerMinLitres:      k.ShowerMinLitres,
			ShowerMinDuration:    time.Duration(k.ShowerMinDuration),
			ShowerMinFlowLPerMin: k.ShowerMinFlowLPerMin,
		},
		Cylinder: cylinder.Params{CapacityL: cy.CapacityLitres, InnerDiameterMM: cy.InnerDiameterMM,
			DomeDepthMM: cy.DomeDepthMM, WaterBottomHeightMM: cy.WaterBottomHeightMM},
		Estimate:                     estimate.Config{ColdFeedC: fc.ColdFeedC, DrawFromMM: cy.ColdInletHeightMM, DrawToMM: cy.HotOutletHeightMM},
		LowHotWaterLitres:            fc.LowHotWaterLitres,
		LowHotWaterClearMarginLitres: fc.LowHotWaterClearMarginLitres,
	}
	for _, t := range fc.Tanks {
		tc := tank.Config{DeviceID: t.DeviceID, StartingOutletUnderread: t.StartingOutletUnderread}
		for _, p := range t.Probes {
			tc.Probes = append(tc.Probes, tank.ProbeConfig{Position: p.Position, Role: profile.Role(p.Role), HeightMM: p.HeightMM})
		}
		c.Tanks = append(c.Tanks, engine.TankConfig{Config: tc, StartingHeatLossWPerK: t.StartingHeatLossWPerK, NominalDrawShare: t.NominalDrawShare})
	}
	return c, c.Validate()
}
