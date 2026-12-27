package limiter

import (
	"context"
	"sync"
	"testing"
	"time"
)

// FR10 §3.3: per-account concurrency bound (default 4) shared across a
// worker's goroutines, with cancellation and idempotent release.

func TestAcquireBoundsConcurrencyPerKey(t *testing.T) {
	l := New(2)
	ctx := context.Background()

	var wg sync.WaitGroup
	var mu sync.Mutex
	inFlight, peak := 0, 0
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			release, err := l.Acquire(ctx, "acct-1")
			if err != nil {
				t.Errorf("acquire: %v", err)
				return
			}
			mu.Lock()
			inFlight++
			if inFlight > peak {
				peak = inFlight
			}
			mu.Unlock()

			time.Sleep(5 * time.Millisecond)

			mu.Lock()
			inFlight--
			mu.Unlock()
			release()
		}()
	}
	wg.Wait()
	if peak > 2 {
		t.Fatalf("peak concurrency = %d, limit 2", peak)
	}
	if peak < 2 {
		t.Fatalf("peak = %d: limiter did not admit up to the limit", peak)
	}
}

func TestKeysAreIndependent(t *testing.T) {
	l := New(1)
	ctx := context.Background()
	relA, err := l.Acquire(ctx, "acct-a")
	if err != nil {
		t.Fatal(err)
	}
	// A different account must not be blocked by acct-a's single slot.
	done := make(chan struct{})
	go func() {
		rel, err := l.Acquire(ctx, "acct-b")
		if err == nil {
			rel()
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("acct-b blocked by acct-a's slot")
	}
	relA()
}

func TestAcquireHonoursContextCancellation(t *testing.T) {
	l := New(1)
	hold, err := l.Acquire(context.Background(), "k")
	if err != nil {
		t.Fatal(err)
	}
	defer hold()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := l.Acquire(ctx, "k"); err == nil {
		t.Fatal("second acquire must fail while the only slot is held")
	}
	// After release the next acquire succeeds.
	hold()
	release, err := l.Acquire(context.Background(), "k")
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	release()
}

func TestReleaseIsIdempotent(t *testing.T) {
	l := New(1)
	release, err := l.Acquire(context.Background(), "k")
	if err != nil {
		t.Fatal(err)
	}
	// Calling release repeatedly must not free extra slots (which would
	// let more than `perAccount` holders in).
	release()
	release()
	release()

	// Fill the single slot again; a second concurrent holder must block.
	second, err := l.Acquire(context.Background(), "k")
	if err != nil {
		t.Fatalf("re-acquire: %v", err)
	}
	defer second()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := l.Acquire(ctx, "k"); err == nil {
		t.Fatal("double-release inflated the semaphore")
	}
}

func TestNonPositiveLimitDefaultsToFour(t *testing.T) {
	for _, n := range []int{0, -3} {
		l := New(n)
		if l.perAccount != 4 {
			t.Fatalf("New(%d).perAccount = %d want 4", n, l.perAccount)
		}
	}
}
