package audit

import (
	"context"
	"fmt"
	"log"
	"sync/atomic"
	"time"
)

// A counter rather than a sync.WaitGroup: WaitGroup forbids an Add racing a
// Wait, and a late Execute during shutdown is exactly that race.
var inFlight atomic.Int64

// save runs one storer.Save in the background, counted so Wait can drain it.
func save(fn func()) {
	inFlight.Add(1)
	go func() {
		defer inFlight.Add(-1)
		// An unrecovered panic in any goroutine kills the whole process — a
		// bug in the Storer must not take the application down with it.
		defer func() {
			if r := recover(); r != nil {
				log.Printf("audit: save panicked: %v", r)
			}
		}()
		fn()
	}()
}

// Wait blocks until every audit already handed to the storer has been saved,
// or ctx is done — call it during graceful shutdown so a deploy doesn't kill
// saves mid-flight. On timeout it returns ctx's error along with how many
// saves were still running; those are lost.
//
// Order matters: call it after everything that can Execute has stopped (HTTP
// server drained, workers and schedulers stopped) and before closing the
// database the storer writes to.
//
// It cannot help when the process is killed outright (SIGKILL, OOM, crash).
func Wait(ctx context.Context) error {
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for inFlight.Load() > 0 {
		select {
		case <-ctx.Done():
			return fmt.Errorf("audit: %d save(s) still in flight: %w", inFlight.Load(), ctx.Err())
		case <-tick.C:
		}
	}
	return nil
}
