package app

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-deed/internal/config"
	"github.com/aurimasniekis/go-deed/internal/store"
)

func testConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg := config.Default()
	cfg.DataDir = filepath.Join(t.TempDir(), "data")
	cfg.HTTP.Listen = "127.0.0.1:0"
	cfg.Management.Listen = "127.0.0.1:0"
	cfg.Mode = config.ModeDevelopment
	cfg.PublicURL = "http://localhost:8080"
	return cfg
}

func get(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url) //nolint:noctx,gosec // test against a loopback listener
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestBootstrapAnswersWhileStarting(t *testing.T) {
	ctx := t.Context()
	b, err := StartBootstrap(ctx, testConfig(t), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close(context.Background())
	b.SetPhase("checking")
	mgmt := "http://" + b.Listeners.Management.Addr().String()
	pub := "http://" + b.Listeners.Public.Addr().String()
	if code, _ := get(t, mgmt+"/healthz"); code != http.StatusOK {
		t.Fatalf("healthz = %d, want 200 (live while starting)", code)
	}
	if code, body := get(t, mgmt+"/readyz"); code != http.StatusServiceUnavailable || !strings.Contains(body, "checking") {
		t.Fatalf("readyz = %d %q, want 503 naming the phase", code, body)
	}
	for _, p := range []string{"/", "/api/v1/projects"} {
		if code, _ := get(t, pub+p); code != http.StatusServiceUnavailable {
			t.Fatalf("public %s = %d, want 503 while starting", p, code)
		}
	}
}

// A corrupt database must never be served: the listeners stay up but answer 503 until Open fails and they are closed.
// While starting, /metrics answers 200 (so up=1) with deed_ready 0 / deed_starting 1; after the handoff the real
// registry takes over with deed_ready 1 / deed_starting 0 and the same build_info series, and no startup-only series.
func TestBootstrapMetricsWhileStartingThenRealRegistry(t *testing.T) {
	cfg := testConfig(t)
	log := slog.New(slog.DiscardHandler)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b, err := StartBootstrap(ctx, cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	b.SetPhase("store.quick_check")
	mgmt := "http://" + b.Listeners.Management.Addr().String()
	code, body := get(t, mgmt+"/metrics")
	if code != http.StatusOK {
		t.Fatalf("starting /metrics = %d, want 200 so the scrape succeeds", code)
	}
	for _, want := range []string{"deed_ready 0\n", "deed_starting 1\n", `deed_startup_phase{phase="store.quick_check"} 1`, "deed_build_info{"} {
		if !strings.Contains(body, want) {
			t.Errorf("starting /metrics lacks %q:\n%s", want, body)
		}
	}
	if n := strings.Count(body, "\ndeed_ready "); n != 1 {
		t.Errorf("deed_ready appears %d times", n)
	}
	a, err := Open(ctx, cfg, log, Options{OnPhase: b.SetPhase})
	if err != nil {
		b.Close(t.Context())
		t.Fatal(err)
	}
	defer a.Close()
	done := make(chan error, 1)
	go func() { done <- a.Serve(ctx, b.Listeners) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if c, _ := get(t, mgmt+"/readyz"); c == http.StatusOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("never became ready")
		}
		time.Sleep(50 * time.Millisecond)
	}
	_, body = get(t, mgmt+"/metrics")
	for _, want := range []string{"deed_ready 1\n", "deed_starting 0\n", "deed_build_info{"} {
		if !strings.Contains(body, want) {
			t.Errorf("ready /metrics lacks %q", want)
		}
	}
	if strings.Contains(body, "deed_startup_phase") {
		t.Error("ready /metrics still has deed_startup_phase")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestBootstrapNeverServesCorruptDatabase(t *testing.T) {
	cfg := testConfig(t)
	if err := store.PrepareDataDir(cfg.DataDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.DataDir, store.DBFile), []byte(strings.Repeat("not a database ", 512)), 0o600); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	b, err := StartBootstrap(t.Context(), cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	mgmt := "http://" + b.Listeners.Management.Addr().String()
	if _, err := Open(t.Context(), cfg, log, Options{OnPhase: b.SetPhase}); err == nil {
		t.Fatal("Open succeeded on a corrupt database")
	}
	if code, _ := get(t, mgmt+"/readyz"); code == http.StatusOK {
		t.Fatal("readyz reported ready after a failed open")
	}
	b.Close(t.Context())
	if _, err := http.Get(mgmt + "/readyz"); err == nil { //nolint:noctx,gosec,bodyclose // expecting a refused connection
		t.Fatal("management listener still open after Close")
	}
}

func TestBootstrapHandoffBecomesReady(t *testing.T) {
	cfg := testConfig(t)
	log := slog.New(slog.DiscardHandler)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b, err := StartBootstrap(ctx, cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	a, err := Open(ctx, cfg, log, Options{OnPhase: b.SetPhase})
	if err != nil {
		b.Close(t.Context())
		t.Fatal(err)
	}
	defer a.Close()
	done := make(chan error, 1)
	go func() { done <- a.Serve(ctx, b.Listeners) }()
	mgmt := "http://" + b.Listeners.Management.Addr().String()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if code, _ := get(t, mgmt+"/readyz"); code == http.StatusOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("never became ready after Serve")
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// If Serve's TLS configuration fails after the bootstrap servers are up, Serve must shut them down.
func TestServeTLSFailureShutsBootstrapDown(t *testing.T) {
	cfg := testConfig(t)
	log := slog.New(slog.DiscardHandler)
	b, err := StartBootstrap(t.Context(), cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	a, err := Open(t.Context(), cfg, log, Options{OnPhase: b.SetPhase})
	if err != nil {
		b.Close(t.Context())
		t.Fatal(err)
	}
	defer a.Close()
	a.Cfg.HTTP.TLSCertFile = filepath.Join(t.TempDir(), "missing.crt")
	a.Cfg.HTTP.TLSKeyFile = filepath.Join(t.TempDir(), "missing.key")
	mgmt := "http://" + b.Listeners.Management.Addr().String()
	if err := a.Serve(t.Context(), b.Listeners); err == nil {
		t.Fatal("Serve succeeded with an unreadable TLS certificate")
	}
	if resp, err := http.Get(mgmt + "/readyz"); err == nil { //nolint:noctx,gosec // expecting a refused connection
		resp.Body.Close()
		t.Fatal("management listener still open after Serve failed")
	}
}
