package main

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sweeney/common/wire/washhouse"
)

// The whole path with one tank and with three: the behaviour document
// names them, a synthetic recording sweeps them, and what the service
// would publish has a topic per tank, every tank in the state, and a
// draw shared and a tank lost among them.
func TestNTanksThroughThePublisher(t *testing.T) {
	for _, n := range []int{1, 3} {
		t.Run(fmt.Sprintf("%d tanks", n), func(t *testing.T) {
			ids := make([]string, n)
			for k := range ids {
				ids[k] = fmt.Sprintf("tank_%d", k+1)
			}
			dir := t.TempDir()
			cfg := writeNTankConfig(t, dir, ids)
			rec := writeNTankRecording(t, dir, ids)
			wire := runOK(t, "-config", cfg, "-wire", rec)

			tankTopics := map[string]bool{}
			var last washhouse.State
			var balanced *washhouse.DrawBalanced
			var lost []string
			for _, l := range strings.Split(strings.TrimSpace(wire), "\n") {
				topic, payload, _ := strings.Cut(l, " ")
				switch {
				case strings.HasPrefix(topic, "water/hot/tank/"):
					tankTopics[strings.TrimPrefix(topic, "water/hot/tank/")] = true
				case topic == "water/hot/state":
					s, err := washhouse.DecodeState([]byte(payload))
					if err != nil {
						t.Fatal(err)
					}
					last = s
				case topic == "water/hot/events":
					ev, err := washhouse.DecodeEvent([]byte(payload))
					if err != nil {
						t.Fatal(err)
					}
					if ev.DrawBalanced != nil {
						balanced = ev.DrawBalanced
					}
					if ev.TankLost != nil {
						lost = append(lost, ev.TankLost.DeviceID)
					}
				}
			}
			if len(tankTopics) != n {
				t.Errorf("tank topics %v, want one for each of %v", tankTopics, ids)
			}
			for _, id := range ids {
				if !tankTopics[id] {
					t.Errorf("no topic for %s", id)
				}
			}
			if len(last.Tanks) != n {
				t.Fatalf("the last state has %d tanks, want %d", len(last.Tanks), n)
			}
			for k, ts := range last.Tanks {
				if ts.DeviceID != ids[k] {
					t.Errorf("state tank %d is %s, want %s", k, ts.DeviceID, ids[k])
				}
			}
			if balanced == nil || len(balanced.Tanks) != n {
				t.Fatalf("draw_balanced %+v, want one with %d tanks", balanced, n)
			}
			sum := 0.0
			for k, ta := range balanced.Tanks {
				if ta.DeviceID != ids[k] || ta.Share == nil {
					t.Fatalf("draw_balanced tank %d: %+v", k, ta)
				}
				sum += float64(*ta.Share)
			}
			if math.Abs(sum-1) > 1e-3 { // shares go out rounded
				t.Errorf("shares sum to %v", sum)
			}
			if len(lost) != 1 || lost[0] != ids[n-1] {
				t.Errorf("tank_lost for %v, want %s alone", lost, ids[n-1])
			}
			if n > 1 && (last.Partial == nil || len(last.Partial.Missing) != 1 || last.Partial.Missing[0] != ids[n-1]) {
				t.Errorf("partial %+v, want %s missing", last.Partial, ids[n-1])
			}
		})
	}
}

// writeNTankConfig is the example document with ids for its tanks, each
// the example's first, the draw split evenly.
func writeNTankConfig(t *testing.T, dir string, ids []string) string {
	t.Helper()
	b, err := os.ReadFile(examplePath)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	first := doc["tanks"].([]any)[0].(map[string]any)
	var tanks []any
	split := []float64{1}
	if len(ids) == 3 {
		split = []float64{0.25, 0.25, 0.5}
	}
	for k, id := range ids {
		tc := map[string]any{}
		for key, v := range first {
			tc[key] = v
		}
		tc["device_id"] = id
		tc["nominal_draw_share"] = split[k]
		tanks = append(tanks, tc)
	}
	doc["tanks"] = tanks
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "behaviour.json")
	if err := os.WriteFile(p, out, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// templates are a recorded tank state and meter message from the
// shower fixture, so the synthetic ones have tanktemp's shape.
func templates(t *testing.T) (state, meter map[string]any) {
	t.Helper()
	f, err := os.Open(fixture)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(z)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() && (state == nil || meter == nil) {
		p := strings.SplitN(sc.Text(), " ", 3)
		var m map[string]any
		switch {
		case strings.HasSuffix(p[1], "/state") && state == nil:
			state = m
			if err := json.Unmarshal([]byte(p[2]), &state); err != nil {
				t.Fatal(err)
			}
		case strings.HasSuffix(p[1], "/meter") && meter == nil:
			if err := json.Unmarshal([]byte(p[2]), &meter); err != nil {
				t.Fatal(err)
			}
		}
	}
	if state == nil || meter == nil {
		t.Fatal("no templates in the fixture")
	}
	return state, meter
}

// writeNTankRecording: the programmer off; every tank swept every 30 s
// at 60 °C; a 30 L draw from t0+5m, after which tank k's bottom two
// probes are 3*(k+1) K cooler; from t0+30m the last tank's probes all
// fail, through t0+40m.
func writeNTankRecording(t *testing.T, dir string, ids []string) string {
	t.Helper()
	stTmpl, mTmpl := templates(t)
	t0 := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	ts := func(at time.Time) string { return at.Format("2006-01-02T15:04:05.000Z") }
	var lines []string
	add := func(at time.Time, topic string, payload any) {
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, fmt.Sprintf("%s %s %s", at.Format("2006-01-02T15:04:05-0700"), topic, b))
	}
	since := t0.Add(-time.Hour)
	seq, count := 0, 0
	meter := func(at time.Time, trigger, level string, pulse *time.Time, closedMS *int) map[string]any {
		m := map[string]any{}
		for k, v := range mTmpl {
			m[k] = v
		}
		seq++
		m["timestamp"], m["trigger"], m["level"], m["seq"] = ts(at), trigger, level, seq
		m["counting_since"], m["count"] = ts(since), count
		m["last_pulse_at"], m["last_closed_ms"], m["last_interval_ms"] = nil, nil, nil
		if pulse != nil {
			m["last_pulse_at"] = ts(*pulse)
		}
		if closedMS != nil {
			m["last_closed_ms"] = *closedMS
		}
		return m
	}
	tankState := func(id string, at time.Time, low float64, blind bool) map[string]any {
		st := map[string]any{}
		for k, v := range stTmpl {
			st[k] = v
		}
		st["device_id"], st["timestamp"] = id, ts(at)
		var sensors []any
		for i, s := range stTmpl["sensors"].([]any) {
			sn := map[string]any{}
			for k, v := range s.(map[string]any) {
				sn[k] = v
			}
			c := 60.0
			if i < 2 {
				c = low
			}
			sn["temp_c"], sn["raw_c"], sn["error"], sn["suspect"] = c, c, nil, nil
			if blind {
				sn["temp_c"], sn["raw_c"], sn["error"] = nil, nil, "crc_mismatch"
			}
			sensors = append(sensors, sn)
		}
		st["sensors"] = sensors
		return st
	}
	type msg struct {
		at      time.Time
		topic   string
		payload any
	}
	var msgs []msg
	start := t0.Add(5 * time.Minute)
	for at := t0; !at.After(t0.Add(40 * time.Minute)); at = at.Add(30 * time.Second) {
		msgs = append(msgs, msg{at, "energy/boiler/sensor/system", map[string]any{"status": map[string]any{
			"event": "HEARTBEAT", "ch": "OFF", "hw": "OFF", "ready": true, "timestamp": at.Format(time.RFC3339)}}})
		msgs = append(msgs, msg{at, "water/hot/tanktemp/meter", "sweep"})
		for k, id := range ids {
			low := 60.0
			if at.After(start) {
				low = 60 - 3*float64(k+1)
			}
			blind := k == len(ids)-1 && !at.Before(t0.Add(30*time.Minute))
			msgs = append(msgs, msg{at, "water/hot/tanktemp/" + id + "/state", tankState(id, at, low, blind)})
		}
	}
	for i := 0; i < 30; i++ {
		at := start.Add(time.Duration(i)*6*time.Second + time.Second)
		msgs = append(msgs, msg{at, "water/hot/tanktemp/meter", "pulse"}, msg{at.Add(2 * time.Second), "water/hot/tanktemp/meter", "open"})
	}
	// in time order, a sweep's meter reading before its tanks' (stable)
	for i := 1; i < len(msgs); i++ {
		for j := i; j > 0 && msgs[j].at.Before(msgs[j-1].at); j-- {
			msgs[j], msgs[j-1] = msgs[j-1], msgs[j]
		}
	}
	var lastPulse *time.Time
	for _, m := range msgs {
		switch m.payload {
		case "sweep":
			add(m.at, m.topic, meter(m.at, "sweep", "open", lastPulse, nil))
		case "pulse":
			count++
			at := m.at
			lastPulse = &at
			add(m.at, m.topic, meter(m.at, "pulse", "closed", lastPulse, nil))
		case "open":
			closed := 2000
			add(m.at, m.topic, meter(m.at, "open", "open", lastPulse, &closed))
		default:
			add(m.at, m.topic, m.payload)
		}
	}
	p := filepath.Join(dir, "recording.log")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}
