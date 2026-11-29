// Package replaytest makes synthetic recordings, in the fixtures' format,
// for what no recorded fixture shows. Test use only.
package replaytest

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fixturesDir is testdata/fixtures, from this file's place in the repo.
func fixturesDir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "testdata", "fixtures")
}

// DripFixture writes a synthetic recording of a steady drip, in the
// fixtures' format, and returns its path: no recorded fixture has real
// creep (sweeney/washhouse#22: what looked like creep was one-litre draws),
// so a test that needs a continuous flow uses this. Six lone litres 10
// min apart, each closed 2 min, with sweeps every 30 s; each message is a
// recorded meter message with its fields moved, so the shape is tanktemp's.
func DripFixture(t testing.TB) string {
	t.Helper()
	f, err := os.Open(filepath.Join(fixturesDir(), "creep-evening.log.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var tmpl map[string]any
	sc := bufio.NewScanner(z)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		p := strings.SplitN(sc.Text(), " ", 3)
		if len(p) == 3 && strings.HasSuffix(p[1], "/meter") {
			if err := json.Unmarshal([]byte(p[2]), &tmpl); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	if tmpl == nil {
		t.Fatal("no meter message to copy")
	}
	start := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	since := start.Add(-time.Minute)
	iso := func(x time.Time) string { return x.UTC().Format("2006-01-02T15:04:05.000Z") }
	var b bytes.Buffer
	seq, count := 0, 0
	lastPulse, closedMS := start, int64(1000)
	level := "open"
	emit := func(at time.Time, trigger string) {
		seq++
		m := map[string]any{}
		for k, v := range tmpl {
			m[k] = v
		}
		m["timestamp"], m["clock_synced"], m["trigger"], m["seq"] = at.UTC().Format(time.RFC3339), true, trigger, seq
		m["counting_since"], m["count"], m["last_pulse_at"], m["level"] = since.Format(time.RFC3339), count, iso(lastPulse), level
		m["last_closed_ms"], m["last_interval_ms"] = closedMS, 600000
		line, _ := json.Marshal(m)
		fmt.Fprintf(&b, "%s water/hot/tanktemp/meter %s\n", at.UTC().Format("2006-01-02T15:04:05-0700"), line)
	}
	emit(start, "sweep")
	for at := start.Add(30 * time.Second); at.Before(start.Add(2 * time.Hour)); at = at.Add(30 * time.Second) {
		off := at.Sub(start)
		if off%(10*time.Minute) == 30*time.Second && off < time.Hour { // a litre closes
			count, lastPulse, level = count+1, at, "closed"
			emit(at, "pulse")
			continue
		}
		if level == "closed" && at.Sub(lastPulse) >= 2*time.Minute { // the reed opens
			level, closedMS = "open", at.Sub(lastPulse).Milliseconds()
			emit(at, "open")
			continue
		}
		emit(at, "sweep")
	}
	path := filepath.Join(t.TempDir(), "drip.log.gz")
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := gzip.NewWriter(out)
	zw.Write(b.Bytes())
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	out.Close()
	return path
}
