package replaytest

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// CheckBaseline holds outputs (name -> bytes) to the SHA-256 of each in
// file, a refactoring guard: what washhouse publishes must not change by
// a byte unless a commit says why. It is not the wire contract (the
// goldens and docs/WIRE.md are).
//
// WASHHOUSE_BASELINE=update rewrites file from these outputs instead.
// WASHHOUSE_BASELINE_OUT=DIR also writes each output to DIR/name, so a
// mismatch can be compared field by field (tools/wirediff.py).
func CheckBaseline(t testing.TB, file string, outs map[string][]byte) {
	t.Helper()
	names := make([]string, 0, len(outs))
	for n := range outs {
		names = append(names, n)
	}
	sort.Strings(names)
	if dir := os.Getenv("WASHHOUSE_BASELINE_OUT"); dir != "" {
		for _, n := range names {
			p := filepath.Join(dir, n)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatalf("baseline out: %v", err)
			}
			if err := os.WriteFile(p, outs[n], 0o644); err != nil {
				t.Fatalf("baseline out: %v", err)
			}
		}
	}
	got := map[string]string{}
	var b strings.Builder
	for _, n := range names {
		sum := sha256.Sum256(outs[n])
		got[n] = hex.EncodeToString(sum[:])
		fmt.Fprintf(&b, "%s  %s\n", got[n], n)
	}
	if os.Getenv("WASHHOUSE_BASELINE") == "update" {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatalf("baseline: %v", err)
		}
		if err := os.WriteFile(file, []byte(b.String()), 0o644); err != nil {
			t.Fatalf("baseline: %v", err)
		}
		return
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("baseline: %v (WASHHOUSE_BASELINE=update writes it)", err)
	}
	want := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if sum, n, ok := strings.Cut(l, "  "); ok {
			want[n] = sum
		}
	}
	for _, n := range names {
		switch w, ok := want[n]; {
		case !ok:
			t.Errorf("baseline: %s is new: not in %s", n, file)
		case w != got[n]:
			t.Errorf("baseline: %s changed (WASHHOUSE_BASELINE_OUT=DIR writes it for tools/wirediff.py)", n)
		}
	}
	for n := range want {
		if _, ok := got[n]; !ok {
			t.Errorf("baseline: %s is gone: in %s but not produced", n, file)
		}
	}
}
