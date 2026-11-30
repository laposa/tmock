package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/laposa/tmock/app-go/internal/httpx"
	"github.com/laposa/tmock/app-go/internal/logx"
	"github.com/laposa/tmock/app-go/openapi"
)

func TestRoutes(t *testing.T) {
	ui := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-From", "ui")
	})
	h := New(Options{UI: ui, Logger: slog.New(slog.DiscardHandler)})

	cases := []struct {
		method, path string
		wantStatus   int
		wantUI       bool
	}{
		{"GET", "/api/status", 200, false},
		{"GET", "/status", 200, false},
		{"HEAD", "/status", 200, false},
		{"POST", "/status", 405, false},
		{"DELETE", "/api/status", 405, false},
		{"GET", "/api/unknown", 404, false},
		{"GET", "/", 200, true},
		{"GET", "/static/app.css", 200, true},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != tc.wantStatus {
			t.Errorf("%s %s: status %d, want %d", tc.method, tc.path, rec.Code, tc.wantStatus)
		}
		if got := rec.Header().Get("X-From") == "ui"; got != tc.wantUI {
			t.Errorf("%s %s: served by UI = %v, want %v", tc.method, tc.path, got, tc.wantUI)
		}
	}
}

func TestWithoutUI(t *testing.T) {
	rec := httptest.NewRecorder()
	New(Options{Logger: slog.New(slog.DiscardHandler)}).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("status %d, want 404", rec.Code)
	}
}

// A panicking UI handler becomes a JSON 500, and the request log records the 500 with the
// route of the inner mux.
func TestPanicIsRecoveredAndLogged(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(logx.NewHandler(slog.LevelDebug, slog.NewJSONHandler(&logs, nil), nil))
	ui := http.NewServeMux()
	ui.HandleFunc("GET /boom/{id}", func(http.ResponseWriter, *http.Request) { panic("kaboom") })

	rec := httptest.NewRecorder()
	New(Options{UI: ui, Logger: logger}).ServeHTTP(rec, httptest.NewRequest("GET", "/boom/1", nil))
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), `"message":"Internal server error"`) {
		t.Fatalf("response %d %q", rec.Code, rec.Body.String())
	}

	var events []string
	var request map[string]any
	for line := range bytes.SplitSeq(bytes.TrimSpace(logs.Bytes()), []byte("\n")) {
		var m map[string]any
		if err := json.Unmarshal(line, &m); err != nil {
			t.Fatal(err)
		}
		events = append(events, m[logx.AttrEventName].(string))
		if m[logx.AttrEventName] == logx.EventHTTPRequest {
			request = m
		}
	}
	if strings.Join(events, ",") != logx.EventHTTPPanic+","+logx.EventHTTPRequest {
		t.Errorf("events %v", events)
	}
	if request[logx.AttrHTTPStatusCode] != float64(500) || request[logx.AttrHTTPRoute] != "/boom/{id}" {
		t.Errorf("request record %v", request)
	}
}

func TestHealthCheckLoggedAtDebug(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(logx.NewHandler(slog.LevelInfo, slog.NewTextHandler(&logs, nil), nil))
	h := New(Options{Logger: logger})
	for _, p := range []string{"/status", "/api/status"} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", p, nil))
	}
	if logs.Len() != 0 {
		t.Errorf("health checks logged at info: %s", logs.String())
	}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/nope", nil))
	if !strings.Contains(logs.String(), "GET /api/nope 404") {
		t.Errorf("other request not logged: %q", logs.String())
	}
}

// Verify item: the headers of spec §9.4 on API and UI responses, but not on the proxy.
func TestSecurityHeadersAndProxyExemption(t *testing.T) {
	ui := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	proxy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Header().Set("X-From", "proxy") })
	h := New(Options{UI: ui, Proxy: proxy, Logger: slog.New(slog.DiscardHandler), Production: true})

	for _, path := range []string{"/api/status", "/status", "/", "/api/unknown"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if !strings.HasPrefix(rec.Header().Get("Content-Security-Policy"), "default-src 'self'") ||
			rec.Header().Get("Strict-Transport-Security") == "" || rec.Header().Get("X-Frame-Options") != "SAMEORIGIN" {
			t.Errorf("%s: headers %v", path, rec.Header())
		}
	}

	// The proxy is transparent: no security headers, and no cross-origin protection.
	r := httptest.NewRequest("POST", "/api/proxy/svc/x", nil)
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	r.Header.Set("Origin", "https://app.example")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != 200 || rec.Header().Get("X-From") != "proxy" || rec.Header().Get("Content-Security-Policy") != "" {
		t.Errorf("proxy: %d %v", rec.Code, rec.Header())
	}
}

// Verify item: a cross-origin browser POST is rejected, while curl passes.
func TestCrossOriginProtection(t *testing.T) {
	ui := http.NewServeMux()
	ui.HandleFunc("POST /ui/things", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusCreated) })
	h := New(Options{UI: ui, Logger: slog.New(slog.DiscardHandler)})

	r := httptest.NewRequest("POST", "http://tmock.test/ui/things", nil)
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	r.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), "Cross-origin request rejected") {
		t.Errorf("cross-site: %d %q", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "http://tmock.test/ui/things", nil)) // like curl
	if rec.Code != 201 {
		t.Errorf("curl: %d %q", rec.Code, rec.Body.String())
	}

	// Without a proxy handler, /api/proxy/ is an unknown API route.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/proxy/svc", nil))
	if rec.Code != 404 || !strings.Contains(rec.Body.String(), `"status":404`) {
		t.Errorf("proxy without handler: %d %q", rec.Code, rec.Body.String())
	}
}

// Unknown API routes and wrong methods are answered in the §6.2 format.
func TestAPIErrorsAreJSON(t *testing.T) {
	h := New(Options{UI: http.NotFoundHandler(), Logger: slog.New(slog.DiscardHandler)})
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/api/unknown", `{"status":404,"message":"Not found"}`, 404},
		{"DELETE", "/api/status", `{"status":405,"message":"Method not allowed"}`, 405},
		{"POST", "/status", `{"status":405,"message":"Method not allowed"}`, 405},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != tc.status || strings.TrimSpace(rec.Body.String()) != tc.body {
			t.Errorf("%s %s: %d %q", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

// A request rejected before routing has no http.route in the request log.
func TestRejectedRequestHasNoRoute(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(logx.NewHandler(slog.LevelDebug, slog.NewJSONHandler(&logs, nil), nil))
	h := New(Options{UI: http.NotFoundHandler(), Logger: logger})
	r := httptest.NewRequest("POST", "/ui/x", nil)
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	h.ServeHTTP(httptest.NewRecorder(), r)
	var rec map[string]any
	if err := json.Unmarshal(logs.Bytes(), &rec); err != nil {
		t.Fatal(err)
	}
	if rec[logx.AttrHTTPStatusCode] != float64(403) || rec[logx.AttrHTTPRoute] != nil {
		t.Errorf("log record %v", rec)
	}
}

// Spec §9.6: proxy requests are logged by the proxy, not twice; the proxy still gets the
// request's trace context (spec §2.4.4) and panic recovery.
func TestProxyHasNoRequestLogButTraceContext(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(logx.NewHandler(slog.LevelDebug, slog.NewJSONHandler(&logs, nil), nil))
	proxy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/proxy/boom/" {
			panic("kaboom")
		}
		logger.InfoContext(r.Context(), "proxied", logx.AttrEventName, logx.EventProxyRequest)
	})
	h := New(Options{Proxy: proxy, Logger: logger})

	r := httptest.NewRequest("GET", "/api/proxy/svc/x", nil)
	r.Header.Set("Traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	h.ServeHTTP(httptest.NewRecorder(), r)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/proxy/boom/", nil))
	if rec.Code != 500 {
		t.Errorf("panic: status %d", rec.Code)
	}

	var events []string
	for line := range bytes.SplitSeq(bytes.TrimSpace(logs.Bytes()), []byte("\n")) {
		var m map[string]any
		if err := json.Unmarshal(line, &m); err != nil {
			t.Fatal(err)
		}
		events = append(events, m[logx.AttrEventName].(string))
		if m[logx.AttrEventName] == logx.EventProxyRequest && m["trace_id"] != "4bf92f3577b34da6a3ce929d0e0e4736" {
			t.Errorf("proxy record without the trace id: %v", m)
		}
	}
	if strings.Join(events, ",") != logx.EventProxyRequest+","+logx.EventHTTPPanic {
		t.Errorf("events %v, want no %s for proxy requests", events, logx.EventHTTPRequest)
	}
}

// Spec §6.5, §9.4: /swagger and /swagger/openapi.json are served by the server, not the UI,
// with the security headers; the page replaces the CSP with its relaxed one.
func TestSwaggerRoutes(t *testing.T) {
	ui := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Header().Set("X-From", "ui") })
	for _, production := range []bool{false, true} {
		h := New(Options{UI: ui, Logger: slog.New(slog.DiscardHandler), Production: production})
		for _, tc := range []struct{ path, csp string }{
			{"/swagger", openapi.CSP},
			{"/swagger/openapi.json", httpx.CSP},
		} {
			if production {
				tc.csp += "; upgrade-insecure-requests"
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest("GET", tc.path, nil))
			if rec.Code != http.StatusOK || rec.Header().Get("X-From") != "" {
				t.Errorf("%s: status %d, X-From %q", tc.path, rec.Code, rec.Header().Get("X-From"))
			}
			if got := rec.Header().Get("Content-Security-Policy"); got != tc.csp {
				t.Errorf("%s (production %v): CSP %q, want %q", tc.path, production, got, tc.csp)
			}
			if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("X-Frame-Options") != "SAMEORIGIN" {
				t.Errorf("%s: security headers missing: %v", tc.path, rec.Header())
			}
		}
	}
}

// Review after I17: a dashboard or REST request that sends its body too slowly is cut
// off at the deadline; a proxy upload is not, and GET requests are not limited.
func TestBodyReadDeadline(t *testing.T) {
	type result struct {
		n   int
		err error
	}
	uiRead := make(chan result, 1)
	ui := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		uiRead <- result{len(b), err}
	})
	proxyRead := make(chan result, 1)
	proxy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		proxyRead <- result{len(b), err}
	})
	srv := httptest.NewServer(New(Options{UI: ui, Proxy: proxy, Logger: slog.New(slog.DiscardHandler), BodyReadTimeout: 300 * time.Millisecond}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")

	// Sends the headers and half a body, waits, then the rest.
	// Runs in its own goroutine: t.Error, not t.Fatal.
	slowPost := func(path string, pause time.Duration) {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: x\r\nContent-Length: 10\r\n\r\n12345", path)
		time.Sleep(pause)
		_, _ = conn.Write([]byte("67890"))
		time.Sleep(100 * time.Millisecond)
	}

	go slowPost("/login", time.Second)
	select {
	case r := <-uiRead:
		if r.err == nil || r.n == 10 {
			t.Errorf("slow body to the UI: read %d bytes, err %v; want a timeout", r.n, r.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the slow body was not cut off")
	}

	go slowPost("/api/proxy/svc/upload", time.Second)
	select {
	case r := <-proxyRead:
		if r.err != nil || r.n != 10 {
			t.Errorf("slow upload through the proxy: read %d bytes, err %v; want all 10", r.n, r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the proxy upload did not arrive")
	}
}
