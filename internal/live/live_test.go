package live_test

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-deed/internal/authn"
	"github.com/aurimasniekis/go-deed/internal/catalog"
	"github.com/aurimasniekis/go-deed/internal/httpapi"
	"github.com/aurimasniekis/go-deed/internal/live"
	"github.com/aurimasniekis/go-deed/internal/testenv"
)

func readEvents(t *testing.T, r *bufio.Reader, n int) []string {
	t.Helper()
	var out []string
	var cur strings.Builder
	deadline := time.Now().Add(5 * time.Second)
	for len(out) < n && time.Now().Before(deadline) {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("read: %v (got %v)", err, out)
		}
		if line == "\n" {
			if s := cur.String(); s != "" && !strings.HasPrefix(s, ":") {
				out = append(out, s)
			}
			cur.Reset()
			continue
		}
		cur.WriteString(line)
	}
	return out
}

// Observed-only changes replace the entity's earlier observed change-log row (ADR-014): subscribers still receive
// every one live, and a resume across the resulting sequence gap replays instead of forcing a resync.
type streamFixture struct {
	env  *testenv.Env
	home *catalog.Project
	open func(lastID string) (*bufio.Reader, func())
}

func newStreamFixture(t *testing.T) *streamFixture {
	t.Helper()
	ctx := context.Background()
	env := testenv.New(t)
	auth := authn.New(env.Store, env.Keyring, env.Audit, authn.Options{Clock: env.Clock, LocalEnabled: true,
		Params: &authn.Params{Version: authn.CurrentParams.Version, Memory: 1024, Time: 1, Threads: 1, KeyLen: 32, SaltLen: 16}})
	home := env.Project(t, "home")
	hub := live.NewHub(env.Catalog, nil, env.Clock, 10)
	if err := hub.Start(ctx); err != nil {
		t.Fatal(err)
	}
	env.Catalog.Notify = hub.Notify
	mux := http.NewServeMux()
	hub.Register(mux, &httpapi.Deps{Authn: auth, Catalog: env.Catalog})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	p := &authn.Principal{UserID: "", AuthAt: env.Clock.Now(), ProjectRoles: map[string]string{home.ID: "viewer"}}
	u, err := auth.CreateUser(ctx, env.Audit.SystemActor(), authn.CreateUserInput{Email: "v@example.com", DisplayName: "V"})
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.SetMember(ctx, env.Audit.SystemActor(), home.ID, u.ID, "viewer"); err != nil {
		t.Fatal(err)
	}
	p.UserID = u.ID
	_, tok, err := auth.CreateAPIToken(ctx, p, authn.CreateAPITokenInput{Name: "t", ExpiresIn: 72 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	open := func(lastID string) (*bufio.Reader, func()) {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v1/stream", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		if lastID != "" {
			req.Header.Set("Last-Event-ID", lastID)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d", resp.StatusCode)
		}
		return bufio.NewReader(resp.Body), func() { _ = resp.Body.Close() }
	}

	return &streamFixture{env: env, home: home, open: open}
}

func idOf(ev string) string { return strings.TrimPrefix(strings.Split(ev, "\n")[0], "id: ") }

func TestStreamObservedChangesAndResumeAcrossGap(t *testing.T) {
	f := newStreamFixture(t)
	env, home, open := f.env, f.home, f.open
	br, done := open("")
	defer done()
	if ev := readEvents(t, br, 1); !strings.Contains(ev[0], "event: hello") {
		t.Fatalf("hello: %v", ev)
	}
	src := env.Source(t, home.ID, "agent", catalog.LayerDiscovered)
	item := catalog.EntityItem{Kind: "server", Name: "web-1", Spec: map[string]any{"hostname": "web-1.example.com"}}
	if _, err := env.Apply(t, src, item, catalog.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	// Skip the source's own change event; wait for the entity's.
	created := readEvents(t, br, 1)[0]
	for !strings.Contains(created, `"object_type":"entity"`) {
		created = readEvents(t, br, 1)[0]
	}
	if !strings.Contains(created, `"action":"created"`) {
		t.Fatalf("created: %v", created)
	}
	var observed []string
	for i := 1; i <= 3; i++ {
		item.Observed = map[string]any{"messages_retained": i}
		if _, err := env.Apply(t, src, item, catalog.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		ev := readEvents(t, br, 1)[0]
		if !strings.Contains(ev, `"action":"observed"`) || !strings.Contains(ev, "/status/observed/messages_retained") {
			t.Fatalf("observed change %d not streamed live: %v", i, ev)
		}
		observed = append(observed, ev)
	}

	// The rows after the created event were coalesced away; resuming from it replays only the latest observed row.
	br2, done2 := open(idOf(created))
	defer done2()
	ev := readEvents(t, br2, 2)
	if !strings.Contains(ev[0], "event: hello") || strings.Contains(strings.Join(ev, ""), "resync") {
		t.Fatalf("resume across a coalesced gap: %v", ev)
	}
	if idOf(ev[1]) != idOf(observed[2]) {
		t.Fatalf("replayed %v; want the latest observed change %v", ev[1], observed[2])
	}
}

// Retention pruning still forces a resync: once the rows after a client's Last-Event-ID are gone, or the next stored
// row is older than the replay window, a reconnect must not replay silently (ADR-014).
func TestStreamResyncAfterPrune(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(f *streamFixture, src *catalog.Source, item catalog.EntityItem, cutoff *time.Time)
	}{
		{"oldest row newer than last+1", func(f *streamFixture, src *catalog.Source, item catalog.EntityItem, cutoff *time.Time) {
			f.env.Clock.Advance(time.Hour)
			*cutoff = f.env.Clock.Now()
			f.env.Clock.Advance(time.Minute)
			item.Spec = map[string]any{"hostname": "web-2.example.com"}
			if _, err := f.env.Apply(t, src, item, catalog.ApplyOpts{}); err != nil {
				t.Fatal(err)
			}
		}},
		{"next row older than replay age", func(f *streamFixture, src *catalog.Source, item catalog.EntityItem, cutoff *time.Time) {
			*cutoff = time.Time{} // nothing pruned; the next stored row is simply too old
			f.env.Clock.Advance(live.ReplayAge + time.Hour)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStreamFixture(t)
			ctx := context.Background()
			src := f.env.Source(t, f.home.ID, "agent", catalog.LayerDiscovered)
			item := catalog.EntityItem{Kind: "server", Name: "web-1", Spec: map[string]any{"hostname": "web-1.example.com"}}
			if _, err := f.env.Apply(t, src, item, catalog.ApplyOpts{}); err != nil {
				t.Fatal(err)
			}
			// The client has seen the stream up to the first change, and the next change exists after it.
			first, err := f.env.Catalog.Changes(ctx, catalog.ChangeFilter{Limit: 1, Ascending: true})
			if err != nil || len(first) != 1 {
				t.Fatalf("changes: %v %v", first, err)
			}
			last := first[0].Seq
			item.Spec = map[string]any{"hostname": "web-1b.example.com"}
			if _, err := f.env.Apply(t, src, item, catalog.ApplyOpts{}); err != nil {
				t.Fatal(err)
			}
			var cutoff time.Time
			tc.setup(f, src, item, &cutoff)
			if !cutoff.IsZero() {
				if n, err := f.env.Catalog.PruneChangeLog(ctx, cutoff); err != nil || n == 0 {
					t.Fatalf("prune: %d %v", n, err)
				}
			}
			br, done := f.open(strconv.FormatInt(last, 10))
			defer done()
			ev := readEvents(t, br, 2)
			joined := strings.Join(ev, "")
			if !strings.Contains(joined, "event: resync") || !strings.Contains(joined, `"reason":"gap"`) {
				t.Fatalf("want resync with reason gap; got %v", ev)
			}
		})
	}
}

func TestStreamResumeAndAuthorization(t *testing.T) {
	env := testenv.New(t)
	ctx := context.Background()
	auth := authn.New(env.Store, env.Keyring, env.Audit, authn.Options{Clock: env.Clock, LocalEnabled: true,
		Params: &authn.Params{Version: authn.CurrentParams.Version, Memory: 1024, Time: 1, Threads: 1, KeyLen: 32, SaltLen: 16}})
	home := env.Project(t, "home")
	secret := env.Project(t, "secret")
	hub := live.NewHub(env.Catalog, nil, env.Clock, 10)
	if err := hub.Start(ctx); err != nil {
		t.Fatal(err)
	}
	env.Catalog.Notify = hub.Notify
	mux := http.NewServeMux()
	d := &httpapi.Deps{Authn: auth, Catalog: env.Catalog}
	hub.Register(mux, d)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	// A viewer token scoped to home only.
	u, err := auth.CreateUser(ctx, env.Audit.SystemActor(), authn.CreateUserInput{Email: "v@example.com", DisplayName: "V"})
	_ = u
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.SetMember(ctx, env.Audit.SystemActor(), home.ID, u.ID, "viewer"); err != nil {
		t.Fatal(err)
	}
	p := &authn.Principal{UserID: u.ID, AuthAt: env.Clock.Now(), ProjectRoles: map[string]string{home.ID: "viewer"}}
	_, tok, err := auth.CreateAPIToken(ctx, p, authn.CreateAPITokenInput{Name: "t", ExpiresIn: 72 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := auth.AuthenticateToken(ctx, tok, ""); err != nil {
		t.Fatalf("token: %v", err)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v1/stream", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b := make([]byte, 500)
		n, _ := resp.Body.Read(b)
		t.Fatalf("status %d: %s", resp.StatusCode, b[:n])
	}
	br := bufio.NewReader(resp.Body)
	if ev := readEvents(t, br, 1); !strings.Contains(ev[0], "event: hello") {
		t.Fatalf("hello: %v", ev)
	}
	hs := env.Source(t, home.ID, "api", "")
	ss := env.Source(t, secret.ID, "api", "")
	if _, err := env.Apply(t, ss, catalog.EntityItem{Kind: "service", Name: "hidden"}, catalog.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.Apply(t, hs, catalog.EntityItem{Kind: "service", Name: "visible"}, catalog.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	ev := readEvents(t, br, 1)
	if !strings.Contains(ev[0], `"visible"`) || strings.Contains(strings.Join(ev, ""), "hidden") {
		t.Fatalf("authorization filter: %v", ev)
	}
	// Resume from the last id: only newer events are replayed.
	id := strings.TrimPrefix(strings.Split(ev[0], "\n")[0], "id: ")
	if _, err := env.Apply(t, hs, catalog.EntityItem{Kind: "service", Name: "later"}, catalog.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	req2, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v1/stream", nil)
	req2.Header.Set("Authorization", "Bearer "+tok)
	req2.Header.Set("Last-Event-ID", id)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	ev2 := readEvents(t, bufio.NewReader(resp2.Body), 2)
	if !strings.Contains(ev2[1], `"later"`) || strings.Contains(ev2[1], `"visible"`) {
		t.Fatalf("resume: %v", ev2)
	}
}
