package document

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// deaf is an Extractor that never looks at its context.
type deaf struct {
	calls   atomic.Int32
	release chan struct{}
}

func (d *deaf) Match(head []byte) bool { return strings.HasPrefix(string(head), "%deaf") }
func (d *deaf) Format() string         { return "deaf" }
func (d *deaf) Extract(context.Context, []byte, Limits) (string, error) {
	d.calls.Add(1)
	<-d.release
	return "words", nil
}

// idle waits until no parser of p is alive.
func idle(p *pool) {
	for {
		p.mu.Lock()
		running, changed := p.running, p.changed
		p.mu.Unlock()
		if running == 0 {
			return
		}
		<-changed
	}
}

func TestAParserReturningCannotUndoARefusal(t *testing.T) {
	ctx, stop := context.WithTimeout(context.Background(), time.Minute)
	defer stop()
	p := newPool(1, 0)
	s, err := p.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s.abandon()
	// The parser returns just as acquire would start to wait for it: the grace
	// is over, so it must not get that far.
	p.beforeWait = s.release
	if _, err := p.acquire(ctx); !errors.Is(err, errParsersStuck) {
		t.Fatal(err)
	}
	s.release()
}

func TestAbandonedParsersAreBounded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.deaf")
	if err := os.WriteFile(path, []byte("%deaf"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := &deaf{release: make(chan struct{})}
	free := func() { close(d.release); idle(parsers) }
	defer func() {
		if free != nil {
			free()
		}
	}()
	// A pool that stops refusing must fail the test, not hang it.
	ctx, stop := context.WithTimeout(context.Background(), time.Minute)
	defer stop()
	read := func() (err error) {
		defer func() {
			if p := recover(); p != nil {
				// Releasing its parser would take the process down with it.
				free = nil
				t.Fatal("a file was opened with no parser to take it: ", p)
			}
		}()
		_, err = Read(ctx, path, Limits{Timeout: time.Millisecond}, d)
		return err
	}
	for range maxParsers {
		if err := read(); err == nil || !strings.Contains(err.Error(), "took longer") {
			t.Fatal(err)
		}
	}
	for range 3 {
		var nc *NotCompared
		if err := read(); !errors.As(err, &nc) || !strings.Contains(nc.Reason, "every parser is still busy") {
			t.Fatal(err)
		}
	}
	if n := d.calls.Load(); n != maxParsers {
		t.Fatalf("%d parsers started, want %d", n, maxParsers)
	}
	free()
	free = nil
	if _, err := Read(ctx, path, Limits{}, d); err != nil {
		t.Fatalf("after the parsers returned: %v", err)
	}
}

// A place held by a parser somebody waits for is waited for, and one given up on
// wakes whoever waits.
func TestWaitingForAParser(t *testing.T) {
	ctx, stop := context.WithTimeout(context.Background(), time.Minute)
	defer stop()
	p := newPool(1, time.Millisecond)
	first, err := p.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	done, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := p.acquire(done); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	got := make(chan error)
	wait := func() {
		s, err := p.acquire(ctx)
		if err == nil {
			s.release()
		}
		got <- err
	}
	go wait()
	first.release()
	first.abandon() // too late to matter
	if err := <-got; err != nil || p.abandoned != 0 {
		t.Fatal(err, p.abandoned)
	}
	second, err := p.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	go wait()
	second.abandon()
	if err := <-got; !errors.Is(err, errParsersStuck) {
		t.Fatal(err)
	}
	second.release()
	if p.running != 0 || p.abandoned != 0 {
		t.Fatal(p.running, p.abandoned)
	}
}
