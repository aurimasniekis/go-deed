package catalog_test

import (
	"context"
	"testing"

	"github.com/aurimasniekis/go-deed/internal/catalog"
	"github.com/aurimasniekis/go-deed/internal/testenv"
)

// Observed-only status churn keeps one change-log row per entity, while every change still gets a new sequence
// number and a live notification (ADR-014).
func TestObservedOnlyChangesCoalesce(t *testing.T) {
	env := testenv.New(t)
	ctx := context.Background()
	p := env.Project(t, "home")
	src := env.Source(t, p.ID, "agent", catalog.LayerDiscovered)
	var notified []int64
	env.Catalog.Notify = func(seq int64) { notified = append(notified, seq) }

	item := func(spec map[string]any, msgs int) catalog.EntityItem {
		return catalog.EntityItem{Kind: "server", Name: "web-1", Spec: spec, Observed: map[string]any{"messages_retained": msgs}}
	}
	res, err := env.Apply(t, src, item(map[string]any{"hostname": "web-1.example.com"}, 0), catalog.ApplyOpts{})
	if err != nil {
		t.Fatal(err)
	}
	actions := func() []string {
		t.Helper()
		evs, err := env.Catalog.Changes(ctx, catalog.ChangeFilter{ObjectID: res.EntityID, Ascending: true})
		if err != nil {
			t.Fatal(err)
		}
		out := make([]string, len(evs))
		for i, e := range evs {
			out[i] = e.Action
		}
		return out
	}
	for i := 1; i <= 20; i++ {
		before := len(notified)
		if _, err := env.Apply(t, src, item(map[string]any{"hostname": "web-1.example.com"}, i), catalog.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		if len(notified) != before+1 || (before > 0 && notified[before] <= notified[before-1]) {
			t.Fatalf("change %d: notifications %v; want one new, higher sequence", i, notified)
		}
	}
	if got := actions(); len(got) != 2 || got[0] != "created" || got[1] != "observed" {
		t.Fatalf("change log after 20 observed changes = %v; want [created observed]", got)
	}
	evs, err := env.Catalog.Changes(ctx, catalog.ChangeFilter{ObjectID: res.EntityID, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	latest, err := env.Catalog.LatestSeq(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if evs[0].Seq != latest || evs[0].Seq != notified[len(notified)-1] {
		t.Fatalf("observed row seq %d, latest %d, last notified %d; want all equal", evs[0].Seq, latest, notified[len(notified)-1])
	}
	if ch, _ := evs[0].Summary["changed"].([]any); len(ch) != 1 || ch[0] != "/status/observed/messages_retained" {
		t.Fatalf("observed summary %v", evs[0].Summary)
	}

	// A semantic update is history and stays; the next observed change replaces only the earlier observed row.
	if _, err := env.Apply(t, src, item(map[string]any{"hostname": "web-1.example.net"}, 20), catalog.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.Apply(t, src, item(map[string]any{"hostname": "web-1.example.net"}, 21), catalog.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if got := actions(); len(got) != 3 || got[0] != "created" || got[1] != "updated" || got[2] != "observed" {
		t.Fatalf("change log = %v; want [created updated observed]", got)
	}

	// Another entity's observed row is not touched.
	other := catalog.EntityItem{Kind: "server", Name: "web-2", Spec: map[string]any{"hostname": "web-2.example.com"}, Observed: map[string]any{"messages_retained": 1}}
	res2, err := env.Apply(t, src, other, catalog.ApplyOpts{})
	if err != nil {
		t.Fatal(err)
	}
	other.Observed = map[string]any{"messages_retained": 2}
	if _, err := env.Apply(t, src, other, catalog.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if got := actions(); len(got) != 3 || got[2] != "observed" {
		t.Fatalf("web-1 change log = %v after web-2 changed", got)
	}
	evs2, err := env.Catalog.Changes(ctx, catalog.ChangeFilter{ObjectID: res2.EntityID})
	if err != nil || len(evs2) != 2 {
		t.Fatalf("web-2 change log %v %v", evs2, err)
	}
}
