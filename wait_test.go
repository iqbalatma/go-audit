package audit

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// gateStorer blocks every Save until release is closed.
type gateStorer struct {
	release chan struct{}
	saved   atomic.Int64
}

func (g *gateStorer) Save(context.Context, Header, []Trail) error {
	<-g.release
	g.saved.Add(1)
	return nil
}

func useGateStorer(t *testing.T) *gateStorer {
	t.Helper()
	g := &gateStorer{release: make(chan struct{})}
	prev := storer
	storer = g
	t.Cleanup(func() { storer = prev })
	return g
}

func TestWaitDrainsInFlightSaves(t *testing.T) {
	g := useGateStorer(t)
	execute(context.Background(), "A")
	time.AfterFunc(50*time.Millisecond, func() { close(g.release) })

	if err := Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := g.saved.Load(); n != 1 {
		t.Fatalf("saved %d, want 1 — Wait returned before the save finished", n)
	}
}

func TestWaitTimesOutAndReportsCount(t *testing.T) {
	g := useGateStorer(t)
	t.Cleanup(func() { close(g.release); _ = Wait(context.Background()) })
	execute(context.Background(), "A")
	execute(context.Background(), "B")

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := Wait(ctx)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want DeadlineExceeded", err)
	}
	if !strings.Contains(err.Error(), "2 save(s)") {
		t.Fatalf("err = %v, want it to report 2 saves in flight", err)
	}
}

func TestWaitWithNothingInFlight(t *testing.T) {
	if err := Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
}
