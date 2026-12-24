package memory

import (
	"runtime/debug"
	"testing"
)

func TestBudget(t *testing.T) {
	for raw, want := range map[string]int64{
		"": 64 * MiB, "max\n": 64 * MiB, "0": 64 * MiB, "-1": 64 * MiB,
		"9223372036854771712": 64 * MiB, // cgroup v1 unlimited
		"67108864\n":          32 * MiB, // 64 MiB container
		"100663296":           48 * MiB,
		"134217728":           64 * MiB,
		"268435456":           64 * MiB,
		"536870912":           64 * MiB, // former production limit
		"1073741824":          64 * MiB,
	} {
		if got := budget(raw); got != want {
			t.Errorf("%q: got %d, want %d", raw, got, want)
		}
	}
}

func TestConfigure(t *testing.T) {
	original := debug.SetMemoryLimit(-1)
	t.Cleanup(func() { debug.SetMemoryLimit(original) })
	t.Setenv("GOMEMLIMIT", "")
	Configure()
	if got := debug.SetMemoryLimit(-1); got != budget(cgroupLimit()) || !Constrained() {
		t.Fatalf("default budget not applied: %d", got)
	}
	// Emulate the initial runtime setting before Configure is called.
	for _, tc := range []struct {
		env         string
		limit       int64
		constrained bool
	}{
		{"32MiB", 32 * MiB, true},
		{"64MiB", 64 * MiB, true},
		{"128MiB", 128 * MiB, false},
		{"off", 1<<63 - 1, false},
	} {
		t.Setenv("GOMEMLIMIT", tc.env)
		debug.SetMemoryLimit(tc.limit)
		Configure()
		if got := debug.SetMemoryLimit(-1); got != tc.limit || Constrained() != tc.constrained {
			t.Fatalf("GOMEMLIMIT=%s changed or misclassified: %d", tc.env, got)
		}
	}
}
