package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/sweeney/washhouse/internal/replay/replaytest"
)

// Every fixture's full output, -wire and -json, is pinned by hash in
// testdata/baseline.sha256: a refactoring must leave it identical. The
// baseline is regenerated (WASHHOUSE_BASELINE=update) only in a commit
// that says which output changed and why.
func TestBaseline(t *testing.T) {
	files, _ := filepath.Glob("../../testdata/fixtures/*.log.gz")
	if len(files) < 11 {
		t.Fatalf("%d fixtures", len(files))
	}
	files = append(files, replaytest.DripFixture(t))
	outs := map[string][]byte{}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".log.gz")
		outs[name+".wire"] = []byte(runOK(t, "-config", examplePath, "-wire", f))
		outs[name+".jsonl"] = []byte(runOK(t, "-config", examplePath, "-json", "-state-every", "0", f))
	}
	replaytest.CheckBaseline(t, filepath.Join("testdata", "baseline.sha256"), outs)
}
