package api

import (
	"context"
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/powerstomp/sovlseek/internal/config"
)

// SecurityConfig controls HTTP binding validation, bearer auth, and Origin checks.
type SecurityConfig struct {
	ListenAddr     string
	AuthToken      string
	AllowedOrigins []string
}

const defaultHTTPListenAddr = "127.0.0.1:12235"

// ValidateSecurity verifies that non-loopback HTTP bindings configure an AuthToken.
func ValidateSecurity(cfg SecurityConfig) error {
	addr := strings.TrimSpace(cfg.ListenAddr)
	if addr == "" {
		addr = defaultHTTPListenAddr
	}
	if !config.IsLoopbackHTTPAddr(addr) && strings.TrimSpace(cfg.AuthToken) == "" {
		return errors.New("http auth token is required when listening on non-loopback address")
	}
	return nil
}

func securityMiddleware(cfg SecurityConfig, next http.Handler) http.Handler {
	listenAddr := strings.TrimSpace(cfg.ListenAddr)
	if listenAddr == "" {
		listenAddr = defaultHTTPListenAddr
	}
	isLoopback := config.IsLoopbackHTTPAddr(listenAddr)
	token := strings.TrimSpace(cfg.AuthToken)

	allowedOrigins := make(map[string]struct{}, len(cfg.AllowedOrigins))
	for _, o := range cfg.AllowedOrigins {
		norm := normalizeOrigin(o)
		if norm != "" {
			allowedOrigins[norm] = struct{}{}
		}
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}

		// Origin guard: whenever an Origin header is supplied (browser requests),
		// verify it is either in AllowedOrigins or a loopback origin on a loopback bind.
		if origin := r.Header.Get("Origin"); origin != "" {
			if !isOriginAllowed(origin, isLoopback, allowedOrigins) {
				http.Error(w, "forbidden origin", http.StatusForbidden)
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}

		// Bearer token guard when AuthToken is configured (mandatory for non-loopback).
		// Static Web UI assets and SPA routes remain readable so the browser can render the token prompt.
		if token != "" && !isPublicStaticRequest(r) {
			if !checkBearerToken(r, token) {
				w.Header().Set("WWW-Authenticate", `Bearer realm="sovlseek"`)
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		}

		next.ServeHTTP(w, r)
	})
}

func isPublicStaticRequest(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	p := r.URL.Path
	if p == "/api" || strings.HasPrefix(p, "/api/") ||
		p == "/debug" || strings.HasPrefix(p, "/debug/") ||
		strings.HasPrefix(p, "/openapi") ||
		p == "/docs" || strings.HasPrefix(p, "/docs/") ||
		p == "/schemas" || strings.HasPrefix(p, "/schemas/") {
		return false
	}
	return true
}

func checkBearerToken(r *http.Request, expected string) bool {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if supplied, ok := strings.CutPrefix(auth, "Bearer "); ok {
		return constantTimeEqual(strings.TrimSpace(supplied), expected)
	}
	// Browser EventSource cannot attach custom Authorization headers; permit ?token= on SSE stream only.
	if r.Method == http.MethodGet && r.URL.Path == "/api/v1/events" {
		if qTok := r.URL.Query().Get("token"); qTok != "" {
			return constantTimeEqual(qTok, expected)
		}
	}
	return false
}

func constantTimeEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func isOriginAllowed(rawOrigin string, isLoopbackBind bool, allowed map[string]struct{}) bool {
	norm := normalizeOrigin(rawOrigin)
	if norm == "" {
		return false
	}
	if _, ok := allowed[norm]; ok {
		return true
	}
	if !isLoopbackBind {
		return false
	}
	u, err := url.Parse(norm)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func normalizeOrigin(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

// ListenAndServe starts the HTTP server on TCP or Unix domain socket and shuts down cleanly on ctx.Done().
func ListenAndServe(ctx context.Context, cfg SecurityConfig, handler http.Handler) error {
	if err := ValidateSecurity(cfg); err != nil {
		return err
	}
	addr := strings.TrimSpace(cfg.ListenAddr)
	if addr == "" {
		addr = defaultHTTPListenAddr
	}

	var ln net.Listener
	var err error
	if sockPath, isUnix := strings.CutPrefix(addr, "unix:"); isUnix {
		sockPath = strings.TrimPrefix(sockPath, "//")
		_ = os.Remove(sockPath)
		ln, err = (&net.ListenConfig{}).Listen(ctx, "unix", sockPath)
		if err != nil {
			return err
		}
		defer func() { _ = os.Remove(sockPath) }()
	} else {
		ln, err = (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
		if err != nil {
			return err
		}
	}

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve(ln)
	}()

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		err := <-errCh
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}
