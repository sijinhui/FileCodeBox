package admin

import (
	"testing"
	"time"
)

func TestCeremonySingleUse(t *testing.T) {
	var flows ceremonies
	id := flows.issue(ceremony{})
	if _, ok := flows.take(id); !ok {
		t.Fatal("missing challenge")
	}
	if _, ok := flows.take(id); ok {
		t.Fatal("challenge replay")
	}
	flows.pending[id] = ceremony{deadline: time.Now().Add(-time.Second)}
	if _, ok := flows.take(id); ok {
		t.Fatal("expired challenge")
	}
	for range 512 {
		if flows.issue(ceremony{}) == "" {
			t.Fatal("capacity")
		}
	}
	if flows.issue(ceremony{}) != "" {
		t.Fatal("unbounded pending challenges")
	}
}
