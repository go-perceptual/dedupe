package document

import (
	"context"
	"errors"
	"sync"
	"time"
)

// maxParsers bounds the parsers alive at once in the process. A parser holds
// its file and all it has built of it until it returns, which may be long after
// Read gave up on it.
const maxParsers = 4

// parserGrace is how long every parser must have been given up on before a
// further file is refused: one that does look at its context needs a moment to
// stop.
const parserGrace = time.Second

var errParsersStuck = errors.New("every parser is still busy with a file it was to have left, so this one was not opened")

var parsers = newPool(maxParsers, parserGrace)

// pool counts the parsers alive, and among them those given up on.
type pool struct {
	size  int
	grace time.Duration

	mu                 sync.Mutex
	running, abandoned int
	// stuck is when the last of size parsers was given up on.
	stuck time.Time
	// changed is closed, and replaced, when a count changes.
	changed chan struct{}
	// beforeWait runs before acquire waits, for a test to change the counts in
	// that window.
	beforeWait func()
}

func newPool(size int, grace time.Duration) *pool {
	return &pool{size: size, grace: grace, changed: make(chan struct{}), beforeWait: func() {}}
}

// slot is the place of one parser. It is free again when the parser has
// returned, never before.
type slot struct {
	pool              *pool
	released, givenUp bool
}

// acquire waits for a free slot. It does not wait for parsers that were given up
// on: when they hold every slot for longer than the grace, it says so.
func (p *pool) acquire(ctx context.Context) (*slot, error) {
	for {
		p.mu.Lock()
		if p.running == p.size {
			changed := p.changed
			var expired <-chan time.Time
			if p.abandoned == p.size {
				wait := p.grace - time.Since(p.stuck)
				// Refused here, under the lock: left to the timer, a parser
				// returning first would have the file opened after all.
				if wait <= 0 {
					p.mu.Unlock()
					return nil, errParsersStuck
				}
				expired = time.After(wait)
			}
			p.mu.Unlock()
			p.beforeWait()
			select {
			case <-changed:
			case <-expired:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			continue
		}
		p.running++
		p.mu.Unlock()
		return &slot{pool: p}, nil
	}
}

// signal wakes whoever waits. The pool is locked.
func (p *pool) signal() {
	close(p.changed)
	p.changed = make(chan struct{})
}

// abandon records that nobody waits for the parser any more.
func (s *slot) abandon() {
	p := s.pool
	p.mu.Lock()
	defer p.mu.Unlock()
	if s.released {
		return
	}
	s.givenUp = true
	p.abandoned++
	if p.abandoned == p.size {
		p.stuck = time.Now()
	}
	p.signal()
}

// release frees the slot.
func (s *slot) release() {
	p := s.pool
	p.mu.Lock()
	defer p.mu.Unlock()
	s.released = true
	p.running--
	if s.givenUp {
		p.abandoned--
	}
	p.signal()
}
