package transfer

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestProgressCannotExtendTotalDeadline(t *testing.T) {
	tx := New(context.Background(), 180*time.Millisecond, 70*time.Millisecond)
	defer tx.Close()
	start := time.Now()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			tx.Progress()
		case <-tx.Context.Done():
			if time.Since(start) < 140*time.Millisecond || !errors.Is(context.Cause(tx.Context), context.DeadlineExceeded) {
				t.Fatalf("progress terminated early or changed total deadline: %v", context.Cause(tx.Context))
			}
			return
		}
	}
}

func TestBudgetPausePreservesIdleTimeAndCancellation(t *testing.T) {
	tx := New(context.Background(), 2*time.Second, 120*time.Millisecond)
	defer tx.Close()
	time.Sleep(40 * time.Millisecond)
	tx.WaitBudget()
	time.Sleep(160 * time.Millisecond)
	if tx.Context.Err() != nil {
		t.Fatal("application waiting counted as network idle")
	}
	tx.ResumeBudget()
	if time.Until(tx.WriteDeadline()) > 110*time.Millisecond {
		t.Fatal("budget wait reset the idle deadline")
	}
	select {
	case <-tx.Context.Done():
		if !errors.Is(context.Cause(tx.Context), ErrIdle) {
			t.Fatal("budget wait erased elapsed idle time")
		}
	case <-time.After(time.Second):
		t.Fatal("upstream stall did not cancel")
	}
	bounded := New(context.Background(), 40*time.Millisecond, time.Second)
	defer bounded.Close()
	bounded.WaitBudget()
	select {
	case <-bounded.Context.Done():
	case <-time.After(time.Second):
		t.Fatal("budget wait ignored total deadline")
	}
}

func TestSharedBudgetBoundsAggregateAndUpdatesWhileWaiting(t *testing.T) {
	budget := &Budget{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for sent := 0; sent < 4096; {
				n, err := budget.Take(ctx, 4096-sent, func() int64 { return 4096 })
				if err != nil {
					t.Error(err)
					return
				}
				sent += n
			}
		}()
	}
	wg.Wait()
	if time.Since(start) < 900*time.Millisecond {
		t.Fatal("connections each received a separate total budget")
	}
	var rate atomic.Int64
	rate.Store(1024)
	budget = &Budget{}
	if _, err := budget.Take(ctx, 1024, rate.Load); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := budget.Take(ctx, 1024, rate.Load); done <- err }()
	time.Sleep(30 * time.Millisecond)
	rate.Store(0)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("disabled limit did not release waiter")
	}
}

func TestBudgetCancellationAndLowRateChunking(t *testing.T) {
	budget := &Budget{}
	rate := func() int64 { return 1024 }
	n, err := budget.Take(context.Background(), 256*1024, rate)
	if err != nil || n != 1024 {
		t.Fatalf("low rate cannot send a large caller buffer: %d %v", n, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := budget.Take(ctx, 1024, rate); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if n, err := budget.Take(context.Background(), 256*1024, func() int64 { return 0 }); err != nil || n != WriteChunk {
		t.Fatal("disabled budget failed bounded write")
	}
}

func TestBudgetLowRatePartialReleasePreventsLargeRequestStarvation(t *testing.T) {
	budget := &Budget{}
	rate := func() int64 { return 2048 }
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// Drain initial burst tokens.
	if _, err := budget.Take(ctx, 2048, rate); err != nil {
		t.Fatal(err)
	}

	// Keep a stream of small 128-byte writers competing while a large 32 KiB writer waits.
	stopSmall := make(chan struct{})
	defer close(stopSmall)
	go func() {
		for {
			select {
			case <-stopSmall:
				return
			default:
				_, _ = budget.Take(ctx, 128, rate)
				time.Sleep(15 * time.Millisecond)
			}
		}
	}()

	n, err := budget.Take(ctx, 32*1024, rate)
	if err != nil {
		t.Fatalf("large request starved under concurrent small writers: %v", err)
	}
	if n < 1 {
		t.Fatalf("expected positive partial grant, got %d", n)
	}
}
