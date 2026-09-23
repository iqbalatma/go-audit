package audit

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

func TestDiffMapsOnlyChangedFields(t *testing.T) {
	before := map[string]any{"name": "old", "price": float64(100), "unchanged": "x"}
	after := map[string]any{"name": "new", "price": float64(100), "unchanged": "x"}

	db, da := diffMaps(before, after)

	if len(db) != 1 || db["name"] != "old" {
		t.Fatalf("diffBefore = %v, want only {name: old}", db)
	}
	if len(da) != 1 || da["name"] != "new" {
		t.Fatalf("diffAfter = %v, want only {name: new}", da)
	}
}

func TestDiffMapsStoresChangedNestedFieldWhole(t *testing.T) {
	before := map[string]any{"meta": map[string]any{"a": float64(1)}, "tags": []any{"x"}}
	after := map[string]any{"meta": map[string]any{"a": float64(2)}, "tags": []any{"x"}}

	db, da := diffMaps(before, after)

	if len(db) != 1 || !reflect.DeepEqual(db["meta"], map[string]any{"a": float64(1)}) {
		t.Fatalf("diffBefore = %v, want only the whole old meta", db)
	}
	if len(da) != 1 || !reflect.DeepEqual(da["meta"], map[string]any{"a": float64(2)}) {
		t.Fatalf("diffAfter = %v, want only the whole new meta", da)
	}
}

func TestAddSingleTrailOnlyNestedChangeStillAudited(t *testing.T) {
	a := &Audit{}
	a.AddSingleTrail("products", 1, map[string]any{"ids": []string{"a"}}, map[string]any{"ids": []string{"a", "b"}}, nil, nil)

	if len(a.trails) != 1 {
		t.Fatalf("expected a trail for a change inside a slice, got %d", len(a.trails))
	}
}

func TestAddSingleTrailStructVsMapNoPhantomChange(t *testing.T) {
	type product struct {
		Qty   int       `json:"qty"`
		Price float64   `json:"price"`
		At    time.Time `json:"at"`
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	a := &Audit{}
	a.AddSingleTrail("products", 1, product{Qty: 5, Price: 100, At: at}, map[string]any{"qty": 5, "price": 100, "at": at}, nil, nil)

	if len(a.trails) != 0 {
		t.Fatalf("same data as struct and map should not differ, got %+v", a.trails[0])
	}
}

func TestAddSingleTrailKeepsLargeIntPrecision(t *testing.T) {
	a := &Audit{}
	a.AddSingleTrail("products", 1, map[string]any{"n": int64(9007199254740993)}, map[string]any{"n": int64(9007199254740992)}, nil, nil)

	if len(a.trails) != 1 {
		t.Fatalf("ints differing past 2^53 must still differ, got %d trails", len(a.trails))
	}
	if got := a.trails[0].Before.(map[string]any)["n"]; got != json.Number("9007199254740993") {
		t.Fatalf("before n = %v (%T), want exact 9007199254740993", got, got)
	}
}

func TestAddRelationalTrailSkipsUnchanged(t *testing.T) {
	a := &Audit{}
	a.AddRelationalTrail("role_permissions", []string{"a", "b"}, []any{"a", "b"}, nil, nil)

	if len(a.trails) != 0 {
		t.Fatalf("expected no trail for an unchanged set, got %d", len(a.trails))
	}
}

func TestAddRelationalTrailRecordsChange(t *testing.T) {
	a := &Audit{}
	a.AddRelationalTrail("role_permissions", []string{"a"}, []string{"a", "b"}, nil, nil)
	a.AddRelationalTrail("role_permissions", nil, []string{"a"}, nil, nil)

	if len(a.trails) != 2 {
		t.Fatalf("expected 2 trails, got %d", len(a.trails))
	}
}

func TestAddSingleTrailNoChangeAddsNoTrail(t *testing.T) {
	a := &Audit{}
	a.AddSingleTrail("products", 1, map[string]any{"name": "x"}, map[string]any{"name": "x"}, nil, nil)

	if len(a.trails) != 0 {
		t.Fatalf("expected 0 trails when nothing changed, got %d", len(a.trails))
	}
}

func TestAddSingleTrailCreateStoresFullAfter(t *testing.T) {
	a := &Audit{}
	a.AddSingleTrail("products", 1, nil, map[string]any{"name": "x"}, nil, nil)

	if len(a.trails) != 1 {
		t.Fatalf("expected 1 trail, got %d", len(a.trails))
	}
	if a.trails[0].Before != nil {
		t.Fatalf("expected nil before on create, got %v", a.trails[0].Before)
	}
}

func TestAddSingleTrailStoresPerTrailTag(t *testing.T) {
	a := &Audit{}
	a.AddSingleTrail("products", 1, nil, map[string]any{"name": "x"}, map[string]any{"level": "important"}, nil)

	if got := a.trails[0].Tag["level"]; got != "important" {
		t.Fatalf("trail tag = %v, want important", got)
	}
}
