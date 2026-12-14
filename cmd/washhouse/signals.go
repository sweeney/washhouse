package main

import (
	"os"
	"os/signal"
	"syscall"
)

// shutdownOn are the signals that shut washhouse down cleanly: SHUTDOWN
// published, the held Influx rows written, the connection closed. SIGHUP
// is one of them since there is no reload: under systemd it becomes a
// tidy restart, where Go's default would end the process at once.
var shutdownOn = []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP}

// shutdownSignals delivers shutdownOn; stop ends the delivery.
func shutdownSignals() (<-chan os.Signal, func()) {
	c := make(chan os.Signal, 1)
	signal.Notify(c, shutdownOn...)
	return c, func() { signal.Stop(c) }
}
