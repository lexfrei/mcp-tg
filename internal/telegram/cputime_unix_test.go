//go:build !windows

package telegram

import (
	"syscall"
	"testing"
	"time"
)

// cpuTime returns the processor time this process has used. Unlike wall time it
// does not grow while other processes keep the machine busy.
func cpuTime(t *testing.T) time.Duration {
	t.Helper()

	var usage syscall.Rusage

	err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage)
	if err != nil {
		t.Fatalf("getrusage: %v", err)
	}

	return time.Duration(usage.Utime.Nano() + usage.Stime.Nano())
}
