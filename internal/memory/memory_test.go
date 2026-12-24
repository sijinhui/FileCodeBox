package memory

import "testing"

func TestBudget(t *testing.T) {
	for raw, want := range map[string]int64{"max\n": 0, "0": 0, "-1": 0, "9223372036854771712": 0, "67108864\n": 32 * MiB, "134217728": 64 * MiB, "1073741824": 0} {
		if got := budget(raw); got != want {
			t.Errorf("%q: got %d, want %d", raw, got, want)
		}
	}
}
