package helper

import (
	"context"
	"sync"
	"time"
)

// state says how good the value of a cell is.
type state int

const (
	ready state = iota // read a short time ago, or the new look is not late yet
	first              // there is no value yet, but there is still time
	late               // the look needs too long. The value is the last one, if there is one
)

// cell keeps the last value of one reader. All who ask at the same time wait for
// the same look, and nobody starts a second one behind a look that hangs.
type cell[T any] struct {
	keep, limit time.Duration

	mu    sync.Mutex
	value T
	read  time.Time     // when the value came, zero without one
	began time.Time     // of the look that runs
	runs  chan struct{} // closed when it ends, nil without one
}

// get gives a value that is not older than keep, and waits for it until ctx ends.
// read has its own limit, so it goes on when the one who asked is gone. With
// false, its value is not kept.
func (c *cell[T]) get(ctx context.Context, read func(context.Context) (T, bool)) (T, state) {
	c.mu.Lock()
	if !c.read.IsZero() && time.Since(c.read) < c.keep {
		defer c.mu.Unlock()
		return c.value, ready
	}
	if c.runs == nil {
		c.runs, c.began = make(chan struct{}), time.Now()
		go c.look(context.WithoutCancel(ctx), read, c.runs)
	}
	runs := c.runs
	c.mu.Unlock()

	select {
	case <-runs:
	case <-ctx.Done():
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.runs != runs: // it ended
		return c.value, ready
	case time.Since(c.began) >= c.limit:
		return c.value, late
	case c.read.IsZero():
		return c.value, first
	}
	return c.value, ready
}

func (c *cell[T]) look(ctx context.Context, read func(context.Context) (T, bool), done chan struct{}) {
	ctx, cancel := context.WithTimeout(ctx, c.limit)
	defer cancel()
	value, keep := read(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.value, c.runs = value, nil
	if keep {
		c.read = time.Now()
	} else {
		c.read = time.Time{}
	}
	close(done)
}
