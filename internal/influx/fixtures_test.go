package influx

import (
	"fmt"
	"github.com/sweeney/washhouse/internal/replay/replaytest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sweeney/washhouse/internal/behaviour"
	"github.com/sweeney/washhouse/internal/engine"
	"github.com/sweeney/washhouse/internal/ingest"
	"github.com/sweeney/washhouse/internal/publish"
	"github.com/sweeney/washhouse/internal/replay"
)

// Over every fixture, as the service publishes it: every message maps;
// no field changes type within a measurement (Influx refuses the batch
// that does, statehouse's review); every point has a field; and each
// draw's draw_balanced lands on its draw_ended's row (same tags, same
// time), never on a row of its own. Through Rows, merged as Influx merges
// a write at a row's time, no tank or system row is written twice, and
// no row keeps a field its last write left out but a draw's.
func TestPointsOverTheFixtures(t *testing.T) {
	f, err := os.Open("../../testdata/behaviour.example.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	bc, ec, err := behaviour.Load(f)
	if err != nil {
		t.Fatal(err)
	}
	paths, err := filepath.Glob("../../testdata/fixtures/*.log.gz")
	// No recorded fixture has a continuous flow since #22, so a synthetic
	// drip shows its row.
	paths = append(paths, replaytest.DripFixture(t))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no fixtures: %v", err)
	}
	m := Mapper{Base: "water/hot", Site: "home"}
	types := map[string]string{} // measurement.field → its Go type
	measurements := map[string]int{}
	balanced := 0
	var written map[string]map[string]any // row → its fields, merged, per fixture
	merge := func(path string, p Point) {
		key := series(p) + " " + p.Time.Format(time.RFC3339Nano)
		was, ok := written[key]
		if !ok {
			written[key] = map[string]any{}
			was = written[key]
		} else if p.Measurement == "hot_water_tank" || p.Measurement == "hot_water_system" {
			t.Errorf("%s: %s written twice", filepath.Base(path), key)
		}
		if p.Measurement != "hot_water_draw" {
			for k := range was {
				if _, ok := p.Fields[k]; !ok {
					t.Errorf("%s: %s keeps %s, which its last write left out", filepath.Base(path), key, k)
				}
			}
		}
		for k, v := range p.Fields {
			was[k] = v
		}
	}
	for _, path := range paths {
		var rows Rows
		written = map[string]map[string]any{}
		eng, err := engine.New(ec)
		if err != nil {
			t.Fatal(err)
		}
		pub, err := publish.New(m.Base)
		if err != nil {
			t.Fatal(err)
		}
		msgs, err := replay.ReadFile(path, replay.Options{Room: bc.RoomTemperatureTopic})
		if err != nil {
			t.Fatal(err)
		}
		drawRows := map[string]time.Time{} // draw_id → its draw_ended row's time
		after := func(ev []engine.Event) {
			out, err := pub.After(eng.State(), ev)
			if err != nil {
				t.Fatal(err)
			}
			for _, msg := range out {
				ps, err := m.Points(msg)
				if err != nil {
					t.Fatalf("%s: %v", filepath.Base(path), err)
				}
				for _, p := range ps {
					for _, w := range rows.Add(p) {
						merge(path, w)
					}
					measurements[p.Measurement]++
					if len(p.Fields) == 0 {
						t.Errorf("%s: a %s point with no fields", filepath.Base(path), p.Measurement)
					}
					for k, v := range p.Fields {
						typ := fmt.Sprintf("%T", v)
						if typ != "float64" && typ != "int64" && typ != "string" {
							t.Errorf("%s.%s is a %s", p.Measurement, k, typ)
						}
						key := p.Measurement + "." + k
						if was, ok := types[key]; ok && was != typ {
							t.Errorf("%s: %s was a %s, now a %s", filepath.Base(path), key, was, typ)
						}
						types[key] = typ
					}
					if p.Measurement != "hot_water_draw" {
						continue
					}
					id := p.Fields["draw_id"].(string)
					if len(p.Tags) != 1 || p.Tags["site"] != "home" {
						t.Errorf("draw %s tags %v", id, p.Tags)
					}
					if _, ok := p.Fields["litres"]; ok { // draw_ended
						drawRows[id] = p.Time
						continue
					}
					balanced++
					if row, ok := drawRows[id]; !ok || !row.Equal(p.Time) {
						t.Errorf("%s: draw %s balanced at %v, its row is at %v (%v)", filepath.Base(path), id, p.Time, row, ok)
					}
				}
			}
		}
		for _, msg := range msgs {
			ev, _ := ingest.Feed[engine.Event](eng, msg)
			after(ev)
		}
		if eng.Pending() {
			after(eng.Tick(eng.State().At.Add(eng.DrawsDoneAfter())))
		}
		for _, w := range rows.Flush() {
			merge(path, w)
		}
	}
	for _, name := range []string{"hot_water_tank", "hot_water_system", "hot_water_draw", "hot_water_draw_tank", "hot_water_continuous_flow"} {
		if measurements[name] == 0 {
			t.Errorf("no fixture wrote %s", name)
		}
	}
	if balanced == 0 {
		t.Error("no draw was balanced")
	}
	t.Logf("points per measurement %v; %d draws balanced", measurements, balanced)
}
