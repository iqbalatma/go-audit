package audit

import (
	"context"
	"errors"
	"testing"
)

type errStorer struct{ err error }

func (e errStorer) Save(context.Context, Header, []Trail) error { return e.err }

func TestSaveIsSynchronous(t *testing.T) {
	c := useStorer(t)
	err := Init(context.Background(), "A", "").AddSingleTrail("t", 1, nil, map[string]any{"a": 1}, nil, nil).Save(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-c:
		if got != "A" {
			t.Fatalf("saved %q, want A", got)
		}
	default:
		t.Fatal("Save returned before the storer ran")
	}
}

func TestSaveReturnsStorerError(t *testing.T) {
	want := errors.New("boom")
	prev := storer
	storer = errStorer{want}
	t.Cleanup(func() { storer = prev })

	err := Init(context.Background(), "A", "").AddSingleTrail("t", 1, nil, map[string]any{"a": 1}, nil, nil).Save(context.Background())
	if !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
}

func TestSaveIgnoresAfterCommitScope(t *testing.T) {
	c := useStorer(t)
	_ = AfterCommit(context.Background(), func(ctx context.Context) error {
		if err := Init(ctx, "A", "").AddSingleTrail("t", 1, nil, map[string]any{"a": 1}, nil, nil).Save(ctx); err != nil {
			t.Fatal(err)
		}
		if len(c) != 1 {
			t.Fatal("Save was queued by AfterCommit instead of saved")
		}
		return errors.New("rollback")
	})
}

func TestSaveWithoutTrailsIsNoop(t *testing.T) {
	prev := storer
	storer = nil
	t.Cleanup(func() { storer = prev })

	if err := Init(context.Background(), "A", "").Save(context.Background()); err != nil {
		t.Fatalf("no trails should be a no-op, got %v", err)
	}
}

func TestSaveWithoutStorer(t *testing.T) {
	prev := storer
	storer = nil
	t.Cleanup(func() { storer = prev })

	err := Init(context.Background(), "A", "").AddSingleTrail("t", 1, nil, map[string]any{"a": 1}, nil, nil).Save(context.Background())
	if !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("err = %v, want ErrNotConfigured", err)
	}
}
