package app

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/aurimasniekis/go-deed/internal/config"
)

// swap is an http.Handler whose target can be replaced while it serves.
type swap struct{ h atomic.Pointer[http.Handler] }

func (s *swap) set(h http.Handler) { s.h.Store(&h) }

func (s *swap) ServeHTTP(w http.ResponseWriter, r *http.Request) { (*s.h.Load()).ServeHTTP(w, r) }

// servers are the two HTTP servers plus the handles Serve needs to take them over.
type servers struct {
	public, mgmt    *http.Server
	pubH, mgmtH     *swap
	pubErr, mgmtErr chan error
}

func startServers(ctx context.Context, cfg *config.Config, tc *tls.Config, ls *Listeners, pub, mgmt http.Handler) *servers {
	c := cfg.HTTP
	s := &servers{pubH: &swap{}, mgmtH: &swap{}, pubErr: make(chan error, 1), mgmtErr: make(chan error, 1)}
	s.pubH.set(pub)
	s.mgmtH.set(mgmt)
	s.public = &http.Server{Handler: s.pubH, ReadHeaderTimeout: c.ReadHeaderTimeout.D(), ReadTimeout: c.ReadTimeout.D(), //nolint:contextcheck // per-request contexts
		WriteTimeout: c.WriteTimeout.D(), IdleTimeout: c.IdleTimeout.D(), MaxHeaderBytes: c.MaxHeaderBytes, TLSConfig: tc,
		BaseContext: func(net.Listener) context.Context { return ctx }}
	s.mgmt = &http.Server{Handler: s.mgmtH, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 60 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10}
	go func() {
		var err error
		if tc != nil {
			err = s.public.ServeTLS(ls.Public, "", "")
		} else {
			err = s.public.Serve(ls.Public)
		}
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		s.pubErr <- err
	}()
	go func() {
		err := s.mgmt.Serve(ls.Management)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		s.mgmtErr <- err
	}()
	return s
}

// startupHandler answers 503 while the app is still starting (public listener); phase names the current step.
func startupHandler(phase func() string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Retry-After", "5")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = fmt.Fprintf(w, "starting: %s\n", phase())
	})
}

// Bootstrap binds both listeners and starts serving immediately, before the database is opened: the public listener
// answers 503 for everything and the management listener answers /healthz (live) and /readyz (503, naming the
// start-up phase). Nothing from the database is served until Open has finished (including the integrity check) and
// Serve swaps the real handlers in, so a corrupt database is never served. Open can take minutes on a large
// database; this keeps the process observable meanwhile.
type Bootstrap struct {
	// Listeners is passed to Serve once Open succeeded.
	Listeners *Listeners
	srv       *servers
	phase     atomic.Pointer[string]
	log       *slog.Logger
}

// StartBootstrap binds the listeners of cfg and starts the start-up servers.
func StartBootstrap(ctx context.Context, cfg *config.Config, log *slog.Logger) (*Bootstrap, error) {
	tc, err := tlsConfig(cfg)
	if err != nil {
		return nil, err
	}
	a := &App{Cfg: cfg}
	ls, err := a.Listen(ctx)
	if err != nil {
		return nil, err
	}
	b := &Bootstrap{Listeners: ls, log: log}
	b.SetPhase("opening")
	mgmt := http.NewServeMux()
	mgmt.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("ok\n"))
	})
	mgmt.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		startupHandler(b.Phase).ServeHTTP(w, r)
	})
	mgmt.Handle("/", startupHandler(b.Phase))
	b.srv = startServers(ctx, cfg, tc, ls, startupHandler(b.Phase), mgmt)
	ls.boot = b.srv
	log.Info("listening; not ready until start-up completes", "event.action", "server.listen", "public", ls.Public.Addr().String(),
		"management", ls.Management.Addr().String())
	return b, nil
}

// SetPhase records the current start-up step (shown by /readyz).
func (b *Bootstrap) SetPhase(p string) { b.phase.Store(&p) }

// Phase is the current start-up step.
func (b *Bootstrap) Phase() string { return *b.phase.Load() }

// Close stops the start-up servers (when Open failed).
func (b *Bootstrap) Close(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = b.srv.public.Shutdown(ctx)
	_ = b.srv.mgmt.Shutdown(ctx)
}
