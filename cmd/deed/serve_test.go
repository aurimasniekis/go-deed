package main

import (
	"bytes"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aurimasniekis/go-deed/internal/config"
	"github.com/aurimasniekis/go-deed/internal/store"
)

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// A valid database with one damaged middle page fails PRAGMA quick_check, not the open or ping. runServe
// must return an error and the public listener must answer only 503 for as long as it is up.
func TestRunServeCorruptMiddlePageNeverServes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	cfg := config.Default()
	cfg.DataDir = dir
	cfg.Mode = config.ModeDevelopment
	cfg.PublicURL = "http://localhost:8080"
	cfg.Management.Listen = "127.0.0.1:0"
	s, err := store.Open(t.Context(), store.Options{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, store.DBFile)
	raw, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	const page = 4096
	pages := len(raw) / page
	if pages < 6 {
		t.Fatalf("database has only %d pages", pages)
	}
	// Overwrite the middle of the file so the header and first page stay valid.
	mid := pages / 2
	for i := mid * page; i < (mid+1)*page; i++ {
		raw[i] = 0xFF
	}
	if err := os.WriteFile(dbPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	pub, mgmt := freeAddr(t), freeAddr(t)
	cfgPath := filepath.Join(t.TempDir(), "deed.yaml")
	yml := fmt.Sprintf("mode: development\ndata_dir: %q\npublic_url: http://localhost:8080\nhttp:\n  listen: %s\nmanagement:\n  listen: %s\n", dir, pub, mgmt)
	if err := os.WriteFile(cfgPath, []byte(yml), 0o600); err != nil {
		t.Fatal(err)
	}

	var stderr bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- runServe(t.Context(), []string{"-config", cfgPath}, nil, &stderr) }()

	var mu sync.Mutex
	var codes []int
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		c := &http.Client{Timeout: time.Second}
		for {
			select {
			case <-stop:
				return
			default:
			}
			resp, err := c.Get("http://" + pub + "/api/v1/system/info") //nolint:noctx // loopback
			if err == nil {
				mu.Lock()
				codes = append(codes, resp.StatusCode)
				mu.Unlock()
				resp.Body.Close()
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()

	var runErr error
	select {
	case runErr = <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("runServe did not return")
	}
	close(stop)
	wg.Wait()
	if runErr == nil {
		t.Fatal("runServe succeeded on a corrupt database")
	}
	if !strings.Contains(runErr.Error(), "quick_check reported") {
		t.Fatalf("error = %v, want a quick_check failure", runErr)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, c := range codes {
		if c != http.StatusServiceUnavailable {
			t.Fatalf("public listener answered %d while the database was corrupt; only 503 is allowed (all: %v)", c, codes)
		}
	}
	if _, err := http.Get("http://" + pub + "/"); err == nil { //nolint:noctx,bodyclose // expecting refusal
		t.Fatal("public listener still open after runServe returned")
	}
}
