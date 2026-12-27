// Package limiter bounds in-flight Google calls per connected account
// (FR10 §3.3: default 4 per account, shared across one worker's goroutines).
package limiter

import (
	"context"
	"sync"
)

type Limiter struct {
	perAccount int
	mu         sync.Mutex
	sems       map[string]chan struct{}
}

// New returns a Limiter allowing perAccount concurrent holders per key
// (account ID). perAccount <= 0 means 4.
func New(perAccount int) *Limiter {
	if perAccount <= 0 {
		perAccount = 4
	}
	return &Limiter{perAccount: perAccount, sems: map[string]chan struct{}{}}
}

// Acquire blocks until a slot for key is free or ctx is done. The returned
// release func is idempotent.
func (l *Limiter) Acquire(ctx context.Context, key string) (func(), error) {
	l.mu.Lock()
	sem, ok := l.sems[key]
	if !ok {
		sem = make(chan struct{}, l.perAccount)
		l.sems[key] = sem
	}
	l.mu.Unlock()
	select {
	case sem <- struct{}{}:
		var once sync.Once
		return func() {
			once.Do(func() { <-sem })
		}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
