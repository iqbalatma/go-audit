package audit

import (
	"context"
	"errors"
	"testing"
	"time"
)

type chanStorer chan string

func (c chanStorer) Save(_ context.Context, h Header, _ []Trail) error {
	c <- h.Action
	return nil
}

// useStorer swaps in a storer that reports each saved action on a channel.
func useStorer(t *testing.T) chanStorer {
	t.Helper()
	c := make(chanStorer, 10)
	prev := storer
	storer = c
	t.Cleanup(func() { storer = prev })
	return c
}

func execute(ctx context.Context, action string) {
	Init(ctx, action, "").AddSingleTrail("t", 1, nil, map[string]any{"a": 1}, nil, nil).Execute(ctx)
}

func expectSaved(t *testing.T, c chanStorer, want ...string) {
	t.Helper()
	for _, w := range want {
		select {
		case got := <-c:
			if got != w {
				t.Fatalf("saved %q, want %q", got, w)
			}
		case <-time.After(time.Second):
			t.Fatalf("%q was never saved", w)
		}
	}
	select {
	case got := <-c:
		t.Fatalf("unexpected save %q", got)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestAfterCommitHoldsUntilSuccess(t *testing.T) {
	c := useStorer(t)
	err := AfterCommit(context.Background(), func(ctx context.Context) error {
		execute(ctx, "A")
		select {
		case <-c:
			t.Fatal("saved before the scope finished")
		case <-time.After(50 * time.Millisecond):
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	expectSaved(t, c, "A")
}

func TestAfterCommitDropsOnError(t *testing.T) {
	c := useStorer(t)
	rollback := errors.New("rollback")
	err := AfterCommit(context.Background(), func(ctx context.Context) error {
		execute(ctx, "A")
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("err = %v, want rollback", err)
	}
	expectSaved(t, c)
}

func TestAfterCommitDropsOnPanic(t *testing.T) {
	c := useStorer(t)
	func() {
		defer func() { _ = recover() }()
		_ = AfterCommit(context.Background(), func(ctx context.Context) error {
			execute(ctx, "A")
			panic("boom")
		})
	}()
	expectSaved(t, c)
}

func TestAfterCommitNestedFailureDropsOnlyInner(t *testing.T) {
	c := useStorer(t)
	_ = AfterCommit(context.Background(), func(ctx context.Context) error {
		execute(ctx, "outer")
		_ = AfterCommit(ctx, func(ctx context.Context) error {
			execute(ctx, "inner")
			return errors.New("savepoint rollback")
		})
		return nil
	})
	expectSaved(t, c, "outer")
}

func TestAfterCommitOuterFailureDropsInner(t *testing.T) {
	c := useStorer(t)
	_ = AfterCommit(context.Background(), func(ctx context.Context) error {
		_ = AfterCommit(ctx, func(ctx context.Context) error {
			execute(ctx, "inner")
			return nil
		})
		return errors.New("outer rollback")
	})
	expectSaved(t, c)
}

func TestExecuteOutsideScopeSavesImmediately(t *testing.T) {
	c := useStorer(t)
	execute(context.Background(), "A")
	expectSaved(t, c, "A")
}
