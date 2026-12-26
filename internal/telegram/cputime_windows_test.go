package telegram

import (
	"syscall"
	"testing"
	"time"
)

// cpuTime is the Windows version of the function in cputime_unix_test.go.
func cpuTime(t *testing.T) time.Duration {
	t.Helper()

	process, err := syscall.GetCurrentProcess()
	if err != nil {
		t.Fatalf("GetCurrentProcess: %v", err)
	}

	var created, exited, kernel, user syscall.Filetime

	err = syscall.GetProcessTimes(process, &created, &exited, &kernel, &user)
	if err != nil {
		t.Fatalf("GetProcessTimes: %v", err)
	}

	// Both count units of 100 ns.
	units := func(ft syscall.Filetime) int64 { return int64(ft.HighDateTime)<<32 + int64(ft.LowDateTime) }

	return time.Duration(units(kernel)+units(user)) * 100
}
