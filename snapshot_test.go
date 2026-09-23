package audit

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

type panicStorer struct{}

func (panicStorer) Save(context.Context, Header, []Trail) error { panic("storer bug") }

func TestStorerPanicDoesNotKillProcess(t *testing.T) {
	prev := storer
	storer = panicStorer{}
	t.Cleanup(func() { storer = prev })

	execute(context.Background(), "A")

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := Wait(ctx); err != nil {
		t.Fatalf("panicking save should still finish and be counted down: %v", err)
	}
	// Reaching here at all means the panic was recovered.
}

func TestUnencodableValueStillAudited(t *testing.T) {
	type bad struct{ C chan int }
	a := &Audit{}
	a.AddSingleTrail("t", 1, bad{}, bad{}, nil, nil)
	a.AddRelationalTrail("t", bad{}, bad{}, nil, nil)

	if len(a.trails) != 2 {
		t.Fatalf("unencodable values must not be read as 'no change', got %d trails", len(a.trails))
	}
}

func TestTrailIsSnapshotOfPassedValue(t *testing.T) {
	type product struct {
		Name string `json:"name"`
	}
	p := &product{Name: "before"}
	a := &Audit{}
	a.AddSingleTrail("products", 1, nil, p, nil, nil)
	a.AddRelationalTrail("products", nil, []*product{p}, nil, nil)
	p.Name = "mutated"

	if got := a.trails[0].After.(map[string]any)["name"]; got != "before" {
		t.Fatalf("single trail after = %v, want the value at AddSingleTrail time", got)
	}
	if got := a.trails[1].After.([]any)[0].(map[string]any)["name"]; got != "before" {
		t.Fatalf("relational trail after = %v, want the value at AddRelationalTrail time", got)
	}
}

func TestTypedNilPointerIsCreate(t *testing.T) {
	type product struct {
		Name string `json:"name"`
	}
	a := &Audit{}
	a.AddSingleTrail("products", 1, (*product)(nil), &product{Name: "x"}, nil, nil)

	if len(a.trails) != 1 || a.trails[0].Before != nil {
		t.Fatalf("typed nil before should read as a create with nil Before, got %+v", a.trails)
	}
}

type captureStorer struct {
	tag atomic.Value
}

func (c *captureStorer) Save(_ context.Context, h Header, _ []Trail) error {
	c.tag.Store(h.Tag["k"])
	return nil
}

func TestBuilderChangesAfterExecuteDoNotLeak(t *testing.T) {
	c := &captureStorer{}
	prev := storer
	storer = c
	t.Cleanup(func() { storer = prev })

	var queued *Audit
	_ = AfterCommit(context.Background(), func(ctx context.Context) error {
		a := Init(ctx, "A", "").SetTag(map[string]any{"k": "at-execute"}).
			AddSingleTrail("t", 1, nil, map[string]any{"a": 1}, nil, nil)
		a.Execute(ctx)
		a.SetTag(map[string]any{"k": "changed-later"}) // must not reach the save
		queued = a
		return nil
	})
	queued.SetTag(map[string]any{"k": "changed-after-commit"}) // races the save without a snapshot

	if err := Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := c.tag.Load(); got != "at-execute" {
		t.Fatalf("saved tag = %v, want the value at Execute time", got)
	}
}
