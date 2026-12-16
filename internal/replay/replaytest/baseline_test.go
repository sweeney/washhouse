package replaytest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeT records failures instead of stopping the test that runs it.
type fakeT struct {
	testing.TB
	errs []string
}

func (f *fakeT) Helper()                   {}
func (f *fakeT) Errorf(s string, a ...any) { f.errs = append(f.errs, fmt.Sprintf(s, a...)) }
func (f *fakeT) Fatalf(s string, a ...any) { f.errs = append(f.errs, fmt.Sprintf(s, a...)); panic(f) }

func check(f *fakeT, file string, outs map[string][]byte) {
	defer func() {
		if r := recover(); r != nil && r != f {
			panic(r)
		}
	}()
	CheckBaseline(f, file, outs)
}

func TestBaselineUpdateThenMatch(t *testing.T) {
	file := filepath.Join(t.TempDir(), "testdata", "baseline.sha256") // the directory is made
	outs := map[string][]byte{"b.wire": []byte("two\n"), "a.wire": []byte("one\n")}
	t.Setenv("WASHHOUSE_BASELINE", "update")
	check(&fakeT{}, file, outs)
	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	// sorted by name, sha256sum's format, so `shasum -c` could read it
	want := "2c8b08da5ce60398e1f19af0e5dccc744df274b826abe585eaba68c525434806  a.wire\n" +
		"27dd8ed44a83ff94d557f9fd0412ed5a8cbca69ea04922d88c01184a07300a5a  b.wire\n"
	if string(got) != want {
		t.Errorf("baseline\n%s\nwant\n%s", got, want)
	}
	t.Setenv("WASHHOUSE_BASELINE", "")
	f := &fakeT{}
	check(f, file, outs)
	if len(f.errs) != 0 {
		t.Errorf("an unchanged output failed: %v", f.errs)
	}
}

func TestBaselineNamesWhatMoved(t *testing.T) {
	file := filepath.Join(t.TempDir(), "baseline.sha256")
	t.Setenv("WASHHOUSE_BASELINE", "update")
	check(&fakeT{}, file, map[string][]byte{"a.wire": []byte("one\n"), "b.wire": []byte("two\n"), "gone.wire": nil})
	t.Setenv("WASHHOUSE_BASELINE", "")
	f := &fakeT{}
	check(f, file, map[string][]byte{"a.wire": []byte("one\n"), "b.wire": []byte("TWO\n"), "new.wire": nil})
	all := strings.Join(f.errs, "\n")
	for _, want := range []string{"b.wire", "new.wire", "gone.wire"} {
		if !strings.Contains(all, want) {
			t.Errorf("no failure names %s: %s", want, all)
		}
	}
	if strings.Contains(all, "a.wire") {
		t.Errorf("a.wire didn't change: %s", all)
	}
}

func TestBaselineWritesOutputsForDiffing(t *testing.T) {
	file := filepath.Join(t.TempDir(), "baseline.sha256")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("WASHHOUSE_BASELINE_OUT", dir)
	check(&fakeT{}, file, map[string][]byte{"a.wire": []byte("one\n")})
	if b, err := os.ReadFile(filepath.Join(dir, "a.wire")); err != nil || string(b) != "one\n" {
		t.Errorf("written %q %v", b, err)
	}
}

func TestBaselineMissingFileFails(t *testing.T) {
	f := &fakeT{}
	check(f, filepath.Join(t.TempDir(), "none.sha256"), map[string][]byte{"a": nil})
	if len(f.errs) == 0 {
		t.Error("a missing baseline passed")
	}
}
