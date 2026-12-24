// Package memory sets a soft Go heap and runtime budget for small containers.
// SQLite, native storage libraries and the kernel need room outside that budget.
package memory

import (
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
)

const MiB = 1 << 20

// Configure is called once, before database initialization. Respect a limit
// chosen by the operator, including an explicit GOMEMLIMIT=off.
func Configure() {
	if _, ok := os.LookupEnv("GOMEMLIMIT"); ok || runtime.GOOS != "linux" {
		return
	}
	for _, path := range []string{"/sys/fs/cgroup/memory.max", "/sys/fs/cgroup/memory/memory.limit_in_bytes"} {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if limit := budget(string(b)); limit > 0 {
			debug.SetMemoryLimit(limit)
		}
		return
	}
}

func budget(raw string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || n <= 0 || n > 256*MiB {
		return 0
	}
	return n / 2
}

// A negative argument queries the current soft limit without changing it.
func Constrained() bool { return debug.SetMemoryLimit(-1) <= 64*MiB }
