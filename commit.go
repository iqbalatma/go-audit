package audit

import (
	"context"
	"sync"
)

// pending holds audits Executed inside an AfterCommit scope, released only
// once that scope's fn succeeds.
type pending struct {
	mu     sync.Mutex
	audits []*Audit
}

func (p *pending) add(a *Audit) {
	p.mu.Lock()
	p.audits = append(p.audits, a)
	p.mu.Unlock()
}

type ctxKeyPendingType struct{}

var ctxKeyPending ctxKeyPendingType

// AfterCommit is the equivalent of Laravel's ShouldDispatchAfterCommit: every
// Execute(ctx) called with the ctx passed to fn is held back, then dispatched
// only if fn returns nil, and dropped if it returns an error or panics.
//
// Wrap your transaction with it and return the transaction's own error, so a
// failed COMMIT counts as a rollback too:
//
//	err := audit.AfterCommit(ctx, func(ctx context.Context) error {
//		return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
//			// ... writes on tx ...
//			audit.Init(ctx, "CREATE_PRODUCT", "create product").
//				AddSingleTrail("products", p.ID, nil, p, nil, nil).
//				Execute(ctx) // queued, not saved yet
//			return nil
//		})
//	})
//
// Scopes nest like savepoints: an inner scope that fails drops only its own
// audits, one that succeeds hands them to the outer scope, and only the
// outermost scope actually dispatches — so an outer rollback still drops them.
func AfterCommit(ctx context.Context, fn func(ctx context.Context) error) error {
	p := &pending{}
	if err := fn(context.WithValue(ctx, ctxKeyPending, p)); err != nil {
		return err
	}

	if parent, ok := ctx.Value(ctxKeyPending).(*pending); ok {
		for _, a := range p.audits {
			parent.add(a)
		}
		return nil
	}
	for _, a := range p.audits {
		a.dispatch(ctx)
	}
	return nil
}
