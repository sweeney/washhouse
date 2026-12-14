package main

import (
	"os"
	"syscall"
	"testing"
	"time"
)

// A SIGHUP is a clean shutdown, as SIGTERM is: SHUTDOWN published, the
// held Influx rows written. Without it Go's default ends the process at
// once (there is no reload any more), and consumers see only the will.
// Were SIGHUP missing from shutdownSignals, this test's own SIGHUP would
// end the test binary.
func TestSIGHUPShutsDownCleanly(t *testing.T) {
	sig, stop := shutdownSignals()
	defer stop()
	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	select {
	case s := <-sig:
		if s != syscall.SIGHUP {
			t.Errorf("got %v", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no SIGHUP on the shutdown channel")
	}
}
