package api

import (
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/pprof"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
	"github.com/powerstomp/solly/internal/buildinfo"

	"github.com/powerstomp/solly/internal/slsk"
	"github.com/powerstomp/solly/internal/transfers"
)

func init() {
	// Emit non-nullable JSON arrays in OpenAPI globally; encoding/json/v2 marshals nil slices as [].
	huma.DefaultArrayNullable = false
}

var jsonV2Format = huma.Format{
	Marshal: func(w io.Writer, v any) error {
		return json.MarshalWrite(w, v)
	},
	Unmarshal: func(data []byte, v any) error {
		return json.Unmarshal(data, v)
	},
}

// Option customizes API construction.
type Option func(*options)

type options struct {
	deps        Dependencies
	security    SecurityConfig
	uiHandler   http.Handler
	enableDebug bool
}

// WithDependencies attaches backend services to the HTTP API.
func WithDependencies(deps Dependencies) Option {
	return func(o *options) {
		o.deps = deps
	}
}

// WithSecurity configures bind-address, auth-token, and Origin checks.
func WithSecurity(sec SecurityConfig) Option {
	return func(o *options) {
		o.security = sec
	}
}

// WithUIHandler mounts an HTTP handler for embedded static Web UI assets under /.
func WithUIHandler(h http.Handler) Option {
	return func(o *options) {
		o.uiHandler = h
	}
}

// WithDebugHandlers mounts runtime debug/pprof endpoints under /debug/pprof/.
func WithDebugHandlers(enable bool) Option {
	return func(o *options) {
		o.enableDebug = enable
	}
}

// NewHandler constructs the HTTP handler with OpenAPI 3.1 routes and security middleware.
func NewHandler(opts ...Option) http.Handler {
	handler, _ := NewAPI(opts...)
	return handler
}

// NewAPI constructs the HTTP handler and underlying huma.API instance.
func NewAPI(opts ...Option) (http.Handler, huma.API) {
	cfg := options{
		security: SecurityConfig{
			ListenAddr: defaultHTTPListenAddr,
		},
	}
	for _, opt := range opts {
		opt(&cfg)
	}

	mux := http.NewServeMux()
	humaCfg := huma.DefaultConfig("solly", buildinfo.Current())
	humaCfg.Info.Description = "Headless Soulseek daemon control plane and SSE stream"
	humaCfg.Formats["application/json"] = jsonV2Format
	humaCfg.Formats["json"] = jsonV2Format
	if cfg.security.AuthToken != "" {
		humaCfg.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
			"bearerAuth": {
				Type:         "http",
				Scheme:       "bearer",
				BearerFormat: "token",
			},
		}
		humaCfg.Security = []map[string][]string{
			{"bearerAuth": {}},
		}
	}

	api := humago.New(mux, humaCfg)

	registerSystemRoutes(api, cfg.deps)
	registerShareRoutes(api, cfg.deps)
	registerSearchRoutes(api, cfg.deps)
	registerBrowseRoutes(api, cfg.deps)
	registerTransferRoutes(api, cfg.deps)
	registerChatRoutes(api, cfg.deps)
	registerPeerRoutes(api, cfg.deps)
	registerSSERoute(api, cfg.deps)

	if cfg.enableDebug {
		mux.HandleFunc("/debug/pprof/", pprof.Index)
		mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
		mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
		mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
		mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	}

	if cfg.uiHandler != nil {
		mux.Handle("/", cfg.uiHandler)
	}

	return securityMiddleware(cfg.security, gzipMiddleware(mux)), api
}

type statusMessageOutput struct {
	Body struct {
		Status string `json:"status"`
	}
}

func okStatus() *statusMessageOutput {
	out := &statusMessageOutput{}
	out.Body.Status = "ok"
	return out
}

func mapErr(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, transfers.ErrTransferNotFound):
		return huma.Error404NotFound(err.Error())
	case errors.Is(err, ErrInvalidInput), errors.Is(err, transfers.ErrInvalidRequest):
		return huma.Error400BadRequest(err.Error())
	case errors.Is(err, ErrConflict), errors.Is(err, transfers.ErrInvalidState):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, ErrTooLarge):
		return huma.NewError(http.StatusRequestEntityTooLarge, err.Error())
	case errors.Is(err, ErrTimeout):
		return huma.NewError(http.StatusGatewayTimeout, err.Error())
	case errors.Is(err, ErrUnavailable), errors.Is(err, slsk.ErrNotConnected), errors.Is(err, slsk.ErrShuttingDown), errors.Is(err, slsk.ErrUserOffline):
		return huma.Error503ServiceUnavailable(err.Error())
	case errors.Is(err, slsk.ErrPeerConnectFailed):
		return huma.NewError(http.StatusBadGateway, err.Error())
	case strings.Contains(err.Error(), "UNIQUE constraint failed"):
		return huma.Error409Conflict("resource already exists")
	default:
		return huma.Error500InternalServerError(err.Error())
	}
}
