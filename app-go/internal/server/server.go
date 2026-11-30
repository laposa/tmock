// Package server assembles the application's single http.Handler (spec §2.2).
//
// It is a backend package, so it must not import the UI (spec §1.3): the UI handler is
// built by cmd/tmock and passed in.
package server

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/laposa/tmock/app-go/internal/api"
	"github.com/laposa/tmock/app-go/internal/httpx"
	"github.com/laposa/tmock/app-go/internal/logx"
	"github.com/laposa/tmock/app-go/openapi"
)

// Options configures the handler.
type Options struct {
	// UI serves every path outside /api/ and /status, except GET /swagger and
	// GET /swagger/openapi.json (other /swagger paths and methods reach it too). If nil,
	// those paths are 404.
	UI http.Handler
	// API adds the REST routes of spec §6.4. If nil, only the health checks are served.
	API *api.API
	// Proxy serves /api/proxy/ (from I09). It gets no security headers, no
	// cross-origin protection (spec §9.3, §9.4) and no request log (it logs its own
	// requests); it applies its own CORS (httpx.ProxyCORS, from I10).
	// If nil, /api/proxy/ paths are unknown API routes. It receives the path as sent, so it
	// must route with its own http.ServeMux, which cleans paths such as /api/proxy/../x.
	Proxy http.Handler
	// Logger receives the request log, panics and unexpected errors. Nil means slog.Default().
	Logger *slog.Logger
	// Production adds HSTS and upgrade-insecure-requests (spec §9.4).
	Production bool
	// BodyReadTimeout bounds how long a dashboard or REST request may take to send its
	// body; 0 means DefaultBodyReadTimeout. The proxy has no such limit.
	BodyReadTimeout time.Duration
}

// DefaultBodyReadTimeout is the time a non-proxy request gets to send its body. The
// server has no ReadTimeout, so that proxy uploads can stream; without this, a client
// sending a body one byte at a time would hold a connection forever, without logging in
// (review after I17). Bodies here are at most 10 MB of forms or JSON.
const DefaultBodyReadTimeout = 30 * time.Second

// New returns the handler for the whole application:
//
//	/api/proxy/*    → trace context → panic recovery → proxy (which logs its own requests)
//	everything else → request log → panic recovery → body read deadline → security headers →
//	                  cross-origin protection → routes
//
// The request log is outside the recovery, so it also records panics. Proxy requests are
// not in the request log: the proxy logs each one as tmock.proxy.request (spec §9.6).
func New(opts Options) http.Handler {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}

	// The API has its own mux, so that an unknown API path is a JSON 404 and a wrong
	// method a JSON 405, instead of falling through to the UI.
	apiMux := http.NewServeMux()
	api.RegisterHealth(apiMux)
	if opts.API != nil {
		opts.API.Register(apiMux)
	}
	apiHandler := httpx.JSONFallback(apiMux)

	mux := http.NewServeMux()
	mux.Handle("/api/", apiHandler)
	mux.Handle("/status", apiHandler)
	openapi.Register(mux, opts.Production)
	if opts.UI != nil {
		mux.Handle("/", opts.UI)
	}
	protected := httpx.SecurityHeaders(opts.Production, httpx.CrossOrigin(mux))

	bodyTimeout := opts.BodyReadTimeout
	if bodyTimeout == 0 {
		bodyTimeout = DefaultBodyReadTimeout
	}
	logged := logx.RequestLog(logger, httpx.Recover(logger, httpx.BodyReadDeadline(bodyTimeout, protected)))
	if opts.Proxy == nil {
		return logged
	}
	// A prefix check rather than a mux, so the request log's http.route only ever comes
	// from the mux that actually routed the request.
	proxy := logx.Traced(httpx.Recover(logger, opts.Proxy))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/proxy/") {
			proxy.ServeHTTP(w, r)
			return
		}
		logged.ServeHTTP(w, r)
	})
}
