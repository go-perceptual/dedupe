package document

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A free slot is taken without waiting, and a full pool is waited for. This file
// sorts first so that a pool which stops granting free slots fails here, by name,
// before a later test waits for one until the suite times out.
func TestAFreeSlotNeedsNoWait(t *testing.T) {
	done, cancel := context.WithCancel(context.Background())
	cancel()
	p := newPool(1, time.Hour)
	s, err := p.acquire(done)
	if err != nil {
		t.Fatalf("a free slot was waited for: %v", err)
	}
	if _, err := p.acquire(done); !errors.Is(err, context.Canceled) {
		t.Fatalf("a full pool granted a slot: %v", err)
	}
	s.release()
}
