// Package transfer coordinates a bounded download, independently of storage
// and HTTP. Only successful body writes count as progress.
package transfer

import (
	"context"
	"errors"
	"sync"
	"time"
)

var ErrIdle = errors.New("download made no sending progress")

type contextKey struct{}

type Transfer struct {
	Context      context.Context
	Deadline     time.Time
	mu           sync.Mutex
	idle         time.Duration
	remaining    time.Duration
	last         time.Time
	waiting      bool
	closed       bool
	timer        *time.Timer
	cancel       context.CancelCauseFunc
	stopDeadline context.CancelFunc
}

func New(parent context.Context, total, idle time.Duration) *Transfer {
	bounded, stop := context.WithTimeout(parent, total)
	ctx, cancel := context.WithCancelCause(bounded)
	t := &Transfer{idle: idle, remaining: idle, last: time.Now(), cancel: cancel, stopDeadline: stop}
	t.Context = context.WithValue(ctx, contextKey{}, t)
	t.Deadline, _ = bounded.Deadline()
	t.timer = time.AfterFunc(idle, t.expire)
	return t
}

func FromContext(ctx context.Context) *Transfer {
	t, _ := ctx.Value(contextKey{}).(*Transfer)
	return t
}

func (t *Transfer) expire() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.waiting {
		return
	}
	left := t.remaining - time.Since(t.last)
	if left > 0 {
		t.timer.Reset(left)
		return
	}
	t.cancel(ErrIdle)
}

func (t *Transfer) Progress() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return
	}
	now := time.Now()
	elapsed := now.Sub(t.last)
	t.remaining, t.last = t.idle, now
	if !t.waiting && (t.idle <= 2*time.Second || elapsed >= 250*time.Millisecond) {
		t.timer.Reset(t.idle)
	}
}

// WaitBudget is paired with ResumeBudget on the same sequential I/O path.
// Preserve elapsed idle time; waiting must not erase a genuine prior stall.
func (t *Transfer) WaitBudget() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.waiting {
		return
	}
	t.remaining -= time.Since(t.last)
	if t.remaining <= 0 {
		t.cancel(ErrIdle)
	}
	t.waiting = true
	t.timer.Stop()
}

func (t *Transfer) ResumeBudget() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || !t.waiting {
		return
	}
	t.waiting, t.last = false, time.Now()
	t.timer.Reset(max(t.remaining, 0))
}

func (t *Transfer) WriteDeadline() time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	deadline := t.last.Add(t.remaining)
	if t.waiting || t.Deadline.Before(deadline) {
		return t.Deadline
	}
	return deadline
}

func (t *Transfer) Close() {
	t.mu.Lock()
	t.closed = true
	t.timer.Stop()
	t.mu.Unlock()
	t.cancel(context.Canceled)
	t.stopDeadline()
}
