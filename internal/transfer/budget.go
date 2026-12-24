package transfer

import (
	"context"
	"sync"
	"time"
)

const WriteChunk = 32 * 1024

// Budget is shared by every proxy-body writer in one application. It does not
// reserve future tokens, so cancellations leave no queue debt behind.
type Budget struct {
	mu     sync.Mutex
	rate   int64
	tokens float64
	last   time.Time
}

func (b *Budget) Take(ctx context.Context, wanted int, rate func() int64) (int, error) {
	wanted = min(wanted, WriteChunk)
	if wanted <= 0 {
		return 0, nil
	}
	waited := false
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		current := rate()
		b.mu.Lock()
		now := time.Now()
		if current <= 0 {
			b.rate, b.tokens, b.last = 0, 0, now
			b.mu.Unlock()
			return wanted, nil
		}
		burst := float64(min(current, 64*1024))
		if b.last.IsZero() || b.rate == 0 {
			b.tokens = burst
		} else if elapsed := now.Sub(b.last); elapsed > 0 {
			// Refill elapsed time at the old rate, then apply the new cap.
			b.tokens = min(burst, b.tokens+elapsed.Seconds()*float64(b.rate))
		}
		b.rate, b.last = current, now
		n := min(wanted, int(burst))
		if b.tokens >= float64(n) {
			b.tokens -= float64(n)
			b.mu.Unlock()
			return n, nil
		}
		// Prevent small-chunk callers from perpetually starving a 32 KiB stream
		// under low rate limits once this caller has already waited for refill.
		if waited && b.tokens >= 1 {
			partial := min(n, int(b.tokens))
			if partial > 0 {
				b.tokens -= float64(partial)
				b.mu.Unlock()
				return partial, nil
			}
		}
		delay := time.Duration((float64(n) - b.tokens) / float64(current) * float64(time.Second))
		b.mu.Unlock()
		waited = true
		// Recheck dynamic policy at least every 100 ms while waiting.
		timer := time.NewTimer(max(time.Millisecond, min(delay, 100*time.Millisecond)))
		select {
		case <-ctx.Done():
			timer.Stop()
			return 0, ctx.Err()
		case <-timer.C:
		}
	}
}
