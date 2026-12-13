package httpapi

import (
	"bytes"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sweeney/washhouse/internal/replay/replaytest"
)

// What the API serves over every fixture is pinned by hash in
// testdata/baseline.sha256 (see cmd/washreplay's TestBaseline): /draws
// each time it changes, then every route at the end (NAME.api), and
// /model on its own (NAME.model), since it echoes the config, which
// changes apart from the rest. The state and tank bodies are the wire's
// payloads, pinned there too.
func TestBaseline(t *testing.T) {
	outs := map[string][]byte{}
	for _, path := range append(fixtures(t), replaytest.DripFixture(t)) {
		rec := NewRecorder(50)
		_, _, raw := exampleBehaviour(t)
		rec.Behaviour(raw, time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC), 50)
		rec.Tuning(exampleTuning(t))
		h := newTestHandler(t, rec)
		var b bytes.Buffer
		serve := func(p string) []byte {
			w := get(h, p, true)
			return []byte(fmt.Sprintf("GET %s %d\n%s\n", p, w.Code, w.Body.Bytes()))
		}
		var last []byte
		replayInto(t, path, rec, func(s *Snapshot) {
			if s.State == nil {
				return
			}
			if d := serve("/api/v1/draws"); !bytes.Equal(d, last) {
				b.Write(d)
				last = d
			}
		})
		s := rec.Snapshot()
		for _, p := range []string{"/api/v1/state", "/api/v1/draws", "/api/v1/tanks/nope"} {
			b.Write(serve(p))
		}
		for _, id := range s.TankIDs {
			b.Write(serve("/api/v1/tanks/" + id))
		}
		if w := get(h, "/api/v1/state", true); w.Code != http.StatusOK {
			t.Fatalf("%s: state %d", path, w.Code)
		}
		name := strings.TrimSuffix(filepath.Base(path), ".log.gz")
		outs[name+".api"] = b.Bytes()
		outs[name+".model"] = serve("/api/v1/model")
	}
	replaytest.CheckBaseline(t, filepath.Join("testdata", "baseline.sha256"), outs)
}
