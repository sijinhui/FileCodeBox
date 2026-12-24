// Package memory selects the Go runtime's soft memory budget at startup.
// Native libraries, file caches and the kernel need room outside that budget.
package memory

import (
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
)

const (
	MiB           = 1 << 20
	defaultBudget = 64 * MiB
)

// Configure runs before database initialization. The runtime has already
// applied any explicit GOMEMLIMIT, including "off".
func Configure() {
	if os.Getenv("GOMEMLIMIT") != "" {
		return
	}
	debug.SetMemoryLimit(budget(cgroupLimit()))
}

func cgroupLimit() string {
	if runtime.GOOS == "linux" {
		for _, path := range []string{"/sys/fs/cgroup/memory.max", "/sys/fs/cgroup/memory/memory.limit_in_bytes"} {
			if b, err := os.ReadFile(path); err == nil {
				return string(b)
			}
		}
	}
	return ""
}

// Keep half of a small container available for memory outside the runtime.
// Missing, unlimited and larger cgroups all use the same default.
func budget(raw string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || n <= 0 {
		return defaultBudget
	}
	return min(defaultBudget, n/2)
}

// A negative argument queries the current soft limit without changing it.
func Constrained() bool { return debug.SetMemoryLimit(-1) <= defaultBudget }
