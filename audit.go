package audit

import (
	"context"
	"errors"
	"log"
	"maps"
	"reflect"
	"slices"
)

// Trail is one changed record captured within an audit.
type Trail struct {
	ObjectTable string
	ObjectID    any
	Before      any
	After       any
	Tag         map[string]any
	Additional  map[string]any
}

// Header is the top-level audit record.
type Header struct {
	Action           string
	Message          string
	AppName          string
	Actor            Actor
	Request          RequestInfo
	EntryObjectTable string
	EntryObjectID    any
	Tag              map[string]any
	Additional       map[string]any
}

// Storer persists a completed audit. Implement it against whatever DB/ORM you use
// (raw database/sql, GORM, sqlx, ...) — this package has no opinion on storage.
type Storer interface {
	Save(ctx context.Context, header Header, trails []Trail) error
}

var (
	storer  Storer
	appName string
)

// Configure sets the storage backend once at startup.
func Configure(s Storer, app string) {
	storer = s
	appName = app
}

// Audit builds one audit record via chained calls, then Execute persists it.
type Audit struct {
	header Header
	trails []Trail
}

// Init starts a new audit, pulling actor/request info already attached to ctx
// (see WithActor / WithRequestInfo, typically set by your HTTP middleware).
func Init(ctx context.Context, action, message string) *Audit {
	return &Audit{
		header: Header{
			Action:  action,
			Message: message,
			AppName: appName,
			Actor:   actorFromContext(ctx),
			Request: requestInfoFromContext(ctx),
		},
	}
}

func (a *Audit) SetEntryObject(table string, id any) *Audit {
	a.header.EntryObjectTable = table
	a.header.EntryObjectID = id
	return a
}

func (a *Audit) SetActor(actor Actor) *Audit {
	a.header.Actor = actor
	return a
}

// SetAppName overrides the default app name set via Configure, for this audit only.
func (a *Audit) SetAppName(name string) *Audit {
	a.header.AppName = name
	return a
}

// SetTag merges into any tags already set — safe to call more than once.
func (a *Audit) SetTag(tag map[string]any) *Audit {
	if a.header.Tag == nil {
		a.header.Tag = map[string]any{}
	}
	maps.Copy(a.header.Tag, tag)
	return a
}

// SetAdditional merges into any additional data already set — safe to call more than once.
func (a *Audit) SetAdditional(additional map[string]any) *Audit {
	if a.header.Additional == nil {
		a.header.Additional = map[string]any{}
	}
	maps.Copy(a.header.Additional, additional)
	return a
}

// AddSingleTrail diffs before/after and appends only the changed fields.
// Pass nil for before on create, nil for after on delete — the full value is
// stored in that case, no trail added when there is no actual change.
// Both sides are copied on the way in, so mutating them afterwards does not
// change what gets saved.
// tag/additional are optional, pass nil when not needed.
func (a *Audit) AddSingleTrail(table string, id any, before, after any, tag, additional map[string]any) *Audit {
	trail := Trail{ObjectTable: table, ObjectID: id, Tag: maps.Clone(tag), Additional: maps.Clone(additional)}

	b, errB := normalize(before)
	af, errA := normalize(after)
	if err := errors.Join(errB, errA); err != nil {
		// Can't compare what can't be encoded — keep the change rather than
		// treating it as "nothing changed" and silently losing the audit.
		log.Printf("audit: %s %v: cannot encode before/after, stored as-is: %v", table, id, err)
		trail.Before, trail.After = before, after
		a.trails = append(a.trails, trail)
		return a
	}

	bm, okB := b.(map[string]any)
	am, okA := af.(map[string]any)
	switch {
	case b == nil || af == nil, !okB || !okA:
		// create, delete, or something that isn't a single record: store whole.
		if reflect.DeepEqual(b, af) {
			return a
		}
		trail.Before, trail.After = b, af
	default:
		diffBefore, diffAfter := diffMaps(bm, am)
		if len(diffBefore) == 0 && len(diffAfter) == 0 {
			return a
		}
		trail.Before, trail.After = diffBefore, diffAfter
	}
	a.trails = append(a.trails, trail)
	return a
}

// AddRelationalTrail stores before/after whole, no diffing — for relation
// sync/attach/detach where the whole set matters, not per-field changes.
// No trail is added when both sides hold the same data. Order counts: the
// same set in a different order is recorded as a change. Both sides are
// copied on the way in, like AddSingleTrail.
// tag/additional are optional, pass nil when not needed.
func (a *Audit) AddRelationalTrail(table string, before, after any, tag, additional map[string]any) *Audit {
	trail := Trail{ObjectTable: table, Tag: maps.Clone(tag), Additional: maps.Clone(additional)}

	b, errB := normalize(before)
	af, errA := normalize(after)
	if err := errors.Join(errB, errA); err != nil {
		log.Printf("audit: %s: cannot encode before/after, stored as-is: %v", table, err)
		trail.Before, trail.After = before, after
		a.trails = append(a.trails, trail)
		return a
	}
	if reflect.DeepEqual(b, af) {
		return a
	}
	trail.Before, trail.After = b, af
	a.trails = append(a.trails, trail)
	return a
}

// Execute persists the audit asynchronously. Inside an AfterCommit scope it
// is held back until that scope succeeds; outside one it is saved right
// away, so call it after your own transaction has committed.
//
// What gets saved is a snapshot taken here: changing the builder afterwards
// (SetTag, another trail) affects neither this save nor a later Execute's.
func (a *Audit) Execute(ctx context.Context) {
	if len(a.trails) == 0 {
		return
	}
	snap := a.snapshot()
	if p, ok := ctx.Value(ctxKeyPending).(*pending); ok {
		p.add(snap)
		return
	}
	snap.dispatch(ctx)
}

// ErrNotConfigured is returned by Save when Configure was never called.
// Execute stays silent in that case; Save can't, since its caller is relying
// on the audit being written.
var ErrNotConfigured = errors.New("audit: no storer configured, call Configure first")

// Save persists the audit synchronously and returns the storer's error.
//
// Use it when an audit must never be lost: call it inside the business
// transaction, with a ctx your Storer reads the transaction from, and return
// its error so a failed audit rolls the change back. Audit and change then
// commit together or not at all — a crash can lose neither.
//
// Unlike Execute it ignores AfterCommit scopes (it is meant to run before the
// commit) and runs no goroutine, so Wait has nothing to drain for it. An audit
// with no trails is a no-op and returns nil, same as Execute.
func (a *Audit) Save(ctx context.Context) error {
	if len(a.trails) == 0 {
		return nil
	}
	if storer == nil {
		return ErrNotConfigured
	}
	snap := a.snapshot()
	return storer.Save(ctx, snap.header, snap.trails)
}

// snapshot copies everything the builder can still change in place. Trail
// Before/After are already private copies (see normalize); the maps are not.
func (a *Audit) snapshot() *Audit {
	s := &Audit{header: a.header, trails: slices.Clone(a.trails)}
	s.header.Tag = maps.Clone(a.header.Tag)
	s.header.Additional = maps.Clone(a.header.Additional)
	return s
}

func (a *Audit) dispatch(ctx context.Context) {
	if storer == nil {
		return
	}
	header, trails := a.header, a.trails
	save(func() {
		if err := storer.Save(context.WithoutCancel(ctx), header, trails); err != nil {
			log.Printf("audit: save failed: %v", err)
		}
	})
}
