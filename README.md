# go-audit

Go library to track changes on your process — who did it, what changed, from what to what. Port of [laravel-audit](https://github.com/iqbalatma/laravel-audit), redesigned to be framework/ORM agnostic: this package has no opinion on your HTTP framework or your database layer.

## Install

```console
go get github.com/iqbalatma/go-audit
```

## How it works

- `Header` — one row per action: actor, request info, entry object, action/message, tag, additional.
- `Trail` — one row per changed record: object table/id, before, after.
- You implement `Storer` to decide where/how these get saved. `go-audit` never touches your DB directly.

## Quick usage

Attach actor & request info to `context.Context` once, in your HTTP middleware — how you do that depends on your framework:

### net/http or chi

`Middleware` is ready to use as-is, no glue code needed:

```go
r := chi.NewRouter() // or any net/http-compatible router
r.Use(middleware.RealIP) // only behind a proxy you control — see "Client IP" below
r.Use(audit.Middleware)

// actor still needs your own auth middleware, chained after:
r.Use(func(next http.Handler) http.Handler {
    return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        if user := getAuthUser(r); user != nil {
            ctx := audit.WithActor(r.Context(), audit.Actor{Table: "users", ID: user.ID, Name: user.Name})
            r = r.WithContext(ctx)
        }
        next.ServeHTTP(w, r)
    })
})
```

### gin

gin's `*gin.Context` isn't an `http.Handler`, so `Middleware` doesn't plug in directly — but `RequestInfoFromHTTP` does the same IP/method/endpoint parsing, called from your own 3-line middleware:

```go
func AuditMiddleware() gin.HandlerFunc {
    return func(c *gin.Context) {
        info := audit.RequestInfoFromHTTP(c.Request)
        info.IPAddress = c.ClientIP() // behind a proxy — see "Client IP" below
        ctx := audit.WithRequestInfo(c.Request.Context(), info)
        if user := getAuthUser(c); user != nil {
            ctx = audit.WithActor(ctx, audit.Actor{Table: "users", ID: user.ID, Name: user.Name})
        }
        c.Request = c.Request.WithContext(ctx)
        c.Next()
    }
}

r := gin.Default()
r.SetTrustedProxies([]string{"10.0.0.0/8"}) // your proxy's address; gin trusts everyone by default
r.Use(AuditMiddleware())
```

### echo

Same pattern, echo just exposes the request via `c.Request()` instead of a struct field:

```go
func AuditMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
    return func(c echo.Context) error {
        info := audit.RequestInfoFromHTTP(c.Request())
        info.IPAddress = c.RealIP() // behind a proxy — see "Client IP" below
        ctx := audit.WithRequestInfo(c.Request().Context(), info)
        if user := getAuthUser(c); user != nil {
            ctx = audit.WithActor(ctx, audit.Actor{Table: "users", ID: user.ID, Name: user.Name})
        }
        c.SetRequest(c.Request().WithContext(ctx))
        return next(c)
    }
}

e := echo.New()
e.IPExtractor = echo.ExtractIPFromXFFHeader() // trusts private ranges by default
e.Use(AuditMiddleware)
```

None of this requires gin/echo as a dependency of `go-audit` — `RequestInfoFromHTTP` takes a plain `*http.Request`, which both frameworks expose.

Then in your service layer, same regardless of framework:

```go
// create — before is nil, full "after" is stored
audit.Init(ctx, "CREATE_PRODUCT", "create product via ProductService.CreateProduct").
    SetEntryObject("products", product.ID).
    AddSingleTrail("products", product.ID, nil, toMap(product), nil, nil).
    Execute(ctx)

// update — only changed fields are stored, with a per-trail tag
audit.Init(ctx, "UPDATE_ROLE", "update role via RoleService.UpdateRole").
    SetEntryObject("roles", role.ID).
    AddSingleTrail("roles", role.ID, beforeMap, toMap(role), map[string]any{"level": "important"}, nil).
    Execute(ctx)

// relation sync — whole before/after set is stored, no diffing
audit.Init(ctx, "SYNC_ROLE_PERMISSIONS", "sync role permissions").
    SetEntryObject("roles", roleID).
    AddRelationalTrail("permissions", before, after, nil, nil).
    Execute(ctx)

// override the app name for one audit instead of using Configure's default
audit.Init(ctx, "CREATE_PRODUCT", "create product").
    SetAppName("Admin Panel").
    SetEntryObject("products", product.ID).
    AddSingleTrail("products", product.ID, nil, toMap(product), nil, nil).
    Execute(ctx)
```

`Execute(ctx)` runs the save in a goroutine and does not block. When an audit must never be lost, use `Save(ctx)` inside your transaction instead — see [Saving inside the transaction](#saving-inside-the-transaction--save).

How before/after are compared:

- Both sides go through a JSON round-trip first, so the same data compares equal whatever Go type holds it — a struct field and a map value, `int` and `float64`, `time.Time` and its string. Numbers come out as `json.Number`, which keeps int64 values past 2^53 exact and marshals back to a plain JSON number.
- The JSON field names (`json:"..."` tags) are the keys. A field tagged `json:"-"` is invisible to the diff.
- A changed nested object or array is stored whole, not diffed inside.
- `AddSingleTrail` with nothing changed, and `AddRelationalTrail` with both sides equal, add no trail. An audit with no trails is not saved at all.
- `AddRelationalTrail` compares in order: the same set in a different order counts as a change. Sort both sides first if order means nothing.
- A trail is a **snapshot**: before/after are copied when the trail is added, and the whole audit again when `Execute` is called. Mutating the struct you passed, or calling `SetTag` on the builder afterwards, does not change what gets saved.
- A typed nil pointer (`(*Product)(nil)`) counts as nil, so it reads as a create/delete like a plain `nil`.
- A value that cannot be JSON-encoded (a `chan` or `func` field, a cycle, a failing `MarshalJSON`) is stored as-is with a log line, rather than treated as "nothing changed" — which would have dropped the audit silently.
- A panic inside your `Storer.Save` is recovered and logged. It loses that audit but never takes the process down.

### Client IP

`RequestInfoFromHTTP` records the TCP peer (`RemoteAddr`) and **never** reads `X-Forwarded-For` or `X-Real-IP`. Any client can send those headers, so trusting them unconditionally lets a caller put whatever IP it likes into the audit — the one field meant to say where a change came from.

Not behind a proxy: nothing to do, `RemoteAddr` is the client.

Behind a reverse proxy (nginx, a load balancer, Cloudflare): `RemoteAddr` is the proxy, so every audit shows the same IP. Let your framework pick the real client IP, because only it knows which proxies to trust:

| Framework | Do this | And configure |
|---|---|---|
| gin | `info.IPAddress = c.ClientIP()` | `r.SetTrustedProxies(...)` — gin trusts **every** proxy by default, which is as spoofable as reading the header yourself |
| echo | `info.IPAddress = c.RealIP()` | `e.IPExtractor = echo.ExtractIPFromXFFHeader(...)` |
| chi / net/http | `r.Use(middleware.RealIP)` before `audit.Middleware` | only when every request really comes through your proxy — `RealIP` trusts the header unconditionally |

## Auditing inside a transaction — `AfterCommit`

The equivalent of Laravel's `ShouldDispatchAfterCommit`: an audit written inside a transaction is saved only if that transaction commits.

### The problem it solves

`Execute(ctx)` saves straight away. Called inside a transaction that later rolls back, it leaves an audit for a change that never happened. `AfterCommit` holds those audits back until the transaction's outcome is known.

### How it behaves

`AfterCommit(ctx, fn)` puts a scope into the `ctx` it passes to `fn`. Every `Execute` called with that scoped `ctx` is queued instead of saved. When `fn` returns:

| `fn` result | Queued audits |
|---|---|
| returns `nil` (committed) | saved |
| returns an error (rolled back, or `COMMIT` itself failed) | dropped |
| panics | dropped, panic propagates |

`Execute` called with a `ctx` that has no scope saves immediately, exactly as before, so existing code keeps working unchanged.

It never touches your database: it only checks whether `fn` returned an error. That is why it works with GORM, `database/sql`, sqlx or anything else, and why the package has no ORM dependency.

### Recommended setup: one transaction helper per app

Laravel can do this globally because `DB::transaction()` is a single global that tracks the transaction level. Go has no such global — only the `ctx` you pass around — so the scope has to live in `ctx`, and the place that opens transactions has to create it.

Put `AfterCommit` in **the one helper every transaction in your app goes through**, and hand the scoped `ctx` to the callback:

```go
// GORM
func Transaction(ctx context.Context, db *gorm.DB, fn func(ctx context.Context, tx *gorm.DB) error) error {
    return audit.AfterCommit(ctx, func(ctx context.Context) error {
        return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
            return fn(ctx, tx)
        })
    })
}
```

```go
// database/sql (sqlx is the same shape)
func Transaction(ctx context.Context, db *sql.DB, fn func(ctx context.Context, tx *sql.Tx) error) error {
    return audit.AfterCommit(ctx, func(ctx context.Context) error {
        tx, err := db.BeginTx(ctx, nil)
        if err != nil {
            return err
        }
        if err := fn(ctx, tx); err != nil {
            _ = tx.Rollback()
            return err
        }
        return tx.Commit() // a failed COMMIT is returned, so the audits are dropped
    })
}
```

Then audit wherever the write happens, using the `ctx` the helper gave you:

```go
err := Transaction(ctx, db, func(ctx context.Context, tx *gorm.DB) error {
    if err := tx.Create(&product).Error; err != nil {
        return err
    }
    audit.Init(ctx, "CREATE_PRODUCT", "create product").
        AddSingleTrail("products", product.ID, nil, product, nil, nil).
        Execute(ctx) // queued, saved after COMMIT
    return nil
})
```

The repository pattern works the same way — pass `ctx` through to the callback:

```go
func (r *Repository) RunInTransaction(ctx context.Context, fn func(ctx context.Context, tx *Repository) error) error {
    return Transaction(ctx, r.db, func(ctx context.Context, tx *gorm.DB) error {
        return fn(ctx, &Repository{db: tx})
    })
}
```

### Rules

1. **Every transaction goes through the helper.** A bare `db.Transaction(...)` has no scope, so an `Execute` inside it saves immediately.
2. **Inside the callback, use the `ctx` it receives — never the outer one.** This is the only real trap. The outer `ctx` has no scope, so `Execute(outerCtx)` saves before the commit, and nothing warns you. Shadowing the name (`func(ctx context.Context, ...)`) makes the outer one unreachable, which is why the examples do it.
3. **Return the transaction's error from `fn`.** Swallowing it (`_ = db.Transaction(...); return nil`) tells `AfterCommit` the commit succeeded.
4. **Outside any transaction, just call `Execute`** after your write. No scope needed.
5. **Don't `Execute` from a goroutine that outlives `fn`.** Its audit joins a queue that was already dispatched (or dropped) and is lost without a trace. Finish all `Execute` calls before `fn` returns.

### Nesting

Scopes nest like savepoints, so a helper that calls another helper behaves correctly:

- An inner scope that fails drops only its own audits; the outer scope's audits are unaffected.
- An inner scope that succeeds hands its audits to the outer scope instead of saving them.
- Only the outermost scope saves, so an outer rollback drops everything, including audits from inner scopes that succeeded.

### Don't scope per HTTP request

Wrapping `AfterCommit` around a whole request in middleware looks attractive — zero changes at call sites — but "the request succeeded" is not "the transaction committed". A handler that commits and then fails on a later step (a follow-up read errors, response is 500) would drop audits for data that *was* saved. Scope the transaction, not the request.

### What it does not do

Saving still happens in a goroutine, not a durable queue. `AfterCommit` fixes *when* audits are saved, not whether they survive the process dying — see `Wait` below for shutdown, or `Save` for audits that must never be lost.

## Graceful shutdown — `Wait`

`Execute` saves in a goroutine, so a process that exits while a save is running loses that audit. `Wait(ctx)` blocks until every save already started has finished, or `ctx` is done:

```go
// on SIGTERM
srv.Shutdown(ctx)       // 1. stop accepting requests, drain in-flight ones
scheduler.Stop()        // 2. stop anything else that can call Execute
if err := audit.Wait(ctx); err != nil {
    log.Printf("%v", err) // 3. "audit: 2 save(s) still in flight: context deadline exceeded"
}
db.Close()              // 4. only now close what the storer writes to
```

- **Order matters.** Everything that can `Execute` must be stopped first, or audits started during `Wait` may still be running when it returns. The database must still be open, or the drained saves just fail.
- **Give it a deadline** shorter than your orchestrator's kill timeout (Docker's default is 10s before `SIGKILL`). On timeout it returns `ctx`'s error with the count of saves that were lost.
- **It only helps a graceful stop.** `SIGKILL`, OOM kill, a crash or power loss still lose in-flight audits. Only writing the audit inside the business transaction, or through a durable queue, survives those.
- **It is useless if your app does not handle `SIGTERM`.** Go's default is to exit immediately, so `Wait` never runs. The app needs signal handling and `http.Server.Shutdown` (gin's `router.Run` has no shutdown hook).

## Saving inside the transaction — `Save`

`Execute` is fire-and-forget: fast, but an audit can be lost if the process dies between your `COMMIT` and the background save, and a failed save is only logged. `Wait` covers a graceful stop, nothing covers `SIGKILL`, OOM or power loss.

When that's not acceptable (medical records, finance, compliance), use `Save(ctx) error`. It writes synchronously and returns the storer's error. Call it **inside** the business transaction and return its error, so the change and its audit commit together or not at all:

```go
err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
    if err := tx.Save(&product).Error; err != nil {
        return err
    }
    return audit.Init(ctx, "UPDATE_PRODUCT", "update product").
        AddSingleTrail("products", product.ID, before, product, nil, nil).
        Save(audit.WithTx(ctx, tx)) // your helper, see below
})
```

Your `Storer` has to write on **the caller's transaction**, not open its own connection — otherwise the audit commits separately and the guarantee is gone. `go-audit` has no opinion on storage, so carrying the transaction is your storer's job; the usual way is through `ctx`:

```go
type txKey struct{}

func WithTx(ctx context.Context, tx *gorm.DB) context.Context {
    return context.WithValue(ctx, txKey{}, tx)
}

func (s *GormStorer) Save(ctx context.Context, h goaudit.Header, trails []goaudit.Trail) error {
    db := s.db
    if tx, ok := ctx.Value(txKey{}).(*gorm.DB); ok {
        db = tx // GORM's Transaction below becomes a SAVEPOINT on it
    }
    return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
        // ... same inserts as the storer below ...
    })
}
```

How it differs from `Execute`:

- **Blocking and returns the error.** A failed audit fails your transaction — that is the point: no audit, no change.
- **Ignores `AfterCommit` scopes.** It is meant to run before the commit, so queuing it for after would defeat it.
- **No goroutine**, so `Wait` has nothing to drain and a storer panic is *not* recovered — it propagates, and your transaction rolls back.
- **`ErrNotConfigured`** when `Configure` was never called (`Execute` stays silent there).
- An audit with no trails is still a no-op returning `nil`.
- Anything done after a successful save that must not happen on rollback — pushing to a live feed, a webhook — belongs after the commit, not in the storer.

## GORM `Storer` implementation

Copy this into your project (e.g. `internal/audit/gorm_storer.go`). It's not part of this module on purpose — adding a GORM dependency to `go-audit` itself would force it on consumers who don't use GORM.

### Models

```go
package audit

import "time"

type AuditModel struct {
    ID               string `gorm:"type:uuid;primaryKey;default:gen_random_uuid()"`
    Action           string
    Message          string
    AppName          string
    ActorTable       string
    ActorID          string
    ActorName        string
    ActorEmail       string
    ActorPhone       string
    IPAddress        string
    Method           string
    Endpoint         string
    UserAgent        string
    EntryObjectTable string
    EntryObjectID    string
    Tag              string // JSON
    Additional       string // JSON
    CreatedAt        time.Time
    Trails           []AuditTrailModel `gorm:"foreignKey:AuditID"`
}

func (AuditModel) TableName() string { return "audits" }

type AuditTrailModel struct {
    ID          string `gorm:"type:uuid;primaryKey;default:gen_random_uuid()"`
    AuditID     string
    ObjectTable string
    ObjectID    string
    Before      string // JSON
    After       string // JSON
    Tag         string // JSON
    Additional  string // JSON
    CreatedAt   time.Time
}

func (AuditTrailModel) TableName() string { return "audit_trails" }
```

### Migration (raw SQL — adapt to your migration tool)

```sql
CREATE TABLE audits (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    action              text,
    message             text,
    app_name            text,
    actor_table         text,
    actor_id            text,
    actor_name          text,
    actor_email         text,
    actor_phone         text,
    ip_address          text,
    method              text,
    endpoint            text,
    user_agent          text,
    entry_object_table  text,
    entry_object_id     text,
    tag                 jsonb,
    additional          jsonb,
    created_at          timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE audit_trails (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    audit_id     uuid NOT NULL REFERENCES audits(id),
    object_table text,
    object_id    text,
    before       jsonb,
    after        jsonb,
    tag          jsonb,
    additional   jsonb,
    created_at   timestamptz NOT NULL DEFAULT now()
);

-- "show full history of this record" — the most common query against this table
CREATE INDEX idx_audits_entry_object ON audits (entry_object_table, entry_object_id);
-- "what did this user do"
CREATE INDEX idx_audits_actor ON audits (actor_table, actor_id);
-- time-range filtering / pagination / retention cleanup
CREATE INDEX idx_audits_created_at ON audits (created_at);

-- Postgres does NOT auto-index foreign key columns (unlike MySQL/InnoDB) —
-- without this, every join from audit_trails back to audits does a seq scan.
CREATE INDEX idx_audit_trails_audit_id ON audit_trails (audit_id);
-- "show every change ever made to this record", independent of which action triggered it
CREATE INDEX idx_audit_trails_object ON audit_trails (object_table, object_id);
```

### Storer

```go
package audit

import (
    "context"
    "encoding/json"
    "fmt"

    goaudit "github.com/iqbalatma/go-audit"
    "gorm.io/gorm"
)

type GormStorer struct {
    db *gorm.DB
}

func NewGormStorer(db *gorm.DB) *GormStorer {
    return &GormStorer{db: db}
}

func (s *GormStorer) Save(ctx context.Context, h goaudit.Header, trails []goaudit.Trail) error {
    return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
        tag, _ := json.Marshal(h.Tag)
        additional, _ := json.Marshal(h.Additional)

        row := AuditModel{
            Action:           h.Action,
            Message:          h.Message,
            AppName:          h.AppName,
            ActorTable:       h.Actor.Table,
            ActorID:          idString(h.Actor.ID),
            ActorName:        h.Actor.Name,
            ActorEmail:       h.Actor.Email,
            ActorPhone:       h.Actor.Phone,
            IPAddress:        h.Request.IPAddress,
            Method:           h.Request.Method,
            Endpoint:         h.Request.Endpoint,
            UserAgent:        h.Request.UserAgent,
            EntryObjectTable: h.EntryObjectTable,
            EntryObjectID:    idString(h.EntryObjectID),
            Tag:              string(tag),
            Additional:       string(additional),
        }
        if err := tx.Create(&row).Error; err != nil {
            return err
        }

        for _, t := range trails {
            before, _ := json.Marshal(t.Before)
            after, _ := json.Marshal(t.After)
            tag, _ := json.Marshal(t.Tag)
            additional, _ := json.Marshal(t.Additional)

            trailRow := AuditTrailModel{
                AuditID:     row.ID,
                ObjectTable: t.ObjectTable,
                ObjectID:    idString(t.ObjectID),
                Before:      string(before),
                After:       string(after),
                Tag:         string(tag),
                Additional:  string(additional),
            }
            if err := tx.Create(&trailRow).Error; err != nil {
                return err
            }
        }
        return nil
    })
}

// idString avoids fmt.Sprint(nil) turning into the literal string "<nil>"
// when an actor or entry object has no id set.
func idString(id any) string {
    if id == nil {
        return ""
    }
    return fmt.Sprint(id)
}
```

### Wire it up at startup

```go
db, _ := gorm.Open(postgres.Open(dsn), &gorm.Config{})
audit.Configure(auditpkg.NewGormStorer(db), "MyApp")
```

## Known limitations (deliberate, see code comments for upgrade path)

- A changed nested object/array is stored whole, not diffed field by field inside.
- No automatic request-body capture (unlike laravel-audit's `user_request` column) — pass what you need via `Additional`.
- No GIN index on the `jsonb` columns — add one (`CREATE INDEX ... USING gin (tag)`) only if you actually query by field *inside* tag/additional/before/after, not preemptively.
- `created_at` uses a plain B-tree index — fine at normal volume. If this table grows into the hundreds of millions of append-only rows, switch it to a BRIN index (`USING brin`) — much smaller and just as fast for a naturally time-ordered table, or partition by month.
- `Execute` saves in a goroutine, not a durable queue — a failed save is not retried, and one in flight when the process is killed (not gracefully stopped, see `Wait`) is lost. Use `Save` inside the transaction when that matters.
