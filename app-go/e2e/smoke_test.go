package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/laposa/tmock/app-go/internal/db/dbtest"
)

const (
	adminEmail    = "e2e@example.com"
	adminPassword = "e2e-smoke-pass"
	traceID       = "4bf92f3577b34da6a3ce929d0e0e4736"
	traceparent   = "00-" + traceID + "-00f067aa0ba902b7-01"
)

// TestSmoke is the whole path a user and a test suite take (spec §11.1): log in through
// the UI endpoints, create a service, a scenario and a client, give the client a
// condition, enable it and assign the scenario, call the proxy as that client and as
// someone else, and see the proxy's request event reach the OpenTelemetry collector with
// the request's trace id.
func TestSmoke(t *testing.T) {
	dsn := dbtest.Schema(t) // skips without TMOCK_TEST_DATABASE_URL
	bin := build(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"from":"upstream","path":%q}`, r.URL.Path)
	}))
	defer upstream.Close()
	col := &collector{}
	otel := httptest.NewServer(col)
	defer otel.Close()

	port := freePort(t)
	env := []string{
		"DATABASE_URL=" + dsn,
		"PORT=" + strconv.Itoa(port),
		"ADMIN_EMAIL=" + adminEmail,
		"ADMIN_PASSWORD=" + adminPassword,
		"OTEL_EXPORTER_OTLP_ENDPOINT=" + otel.URL,
		"OTEL_BLRP_SCHEDULE_DELAY=100",
		"LOG_LEVEL=info",
	}
	run(t, bin, env, "migrate")
	run(t, bin, env, "seed")
	base := serve(t, bin, env, port)

	// Log in through the UI's form, as a browser does.
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp := post(t, c, base+"/login", url.Values{"email": {adminEmail}, "password": {adminPassword}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
		t.Fatalf("login: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}

	// A service, a scenario (418 with a header, on the path "hello") and a client.
	ok(t, post(t, c, base+"/ui/services", url.Values{"path": {"e2e"}, "name": {"E2E"}, "upstreamUrl": {upstream.URL}}), "create service")
	ok(t, post(t, c, base+"/ui/scenarios", url.Values{
		"name": {"teapot"}, "service": {"e2e"},
		"requestPathEnabled": {"on"}, "requestPath": {"hello"},
		"responseCodeEnabled": {"on"}, "responseCode": {"418"},
		"responseHeadersEnabled": {"on"}, "headerName": {"X-E2E"}, "headerValue": {"yes"},
	}), "create scenario")
	ok(t, post(t, c, base+"/ui/clients", url.Values{"name": {"e2e-client"}}), "create client")

	// Their ids, from the REST API with the same session.
	var clients []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	getJSON(t, c, base+"/api/client", &clients)
	var scenarios []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	getJSON(t, c, base+"/api/scenario", &scenarios)
	if len(clients) != 1 || len(scenarios) != 1 {
		t.Fatalf("clients %v, scenarios %v", clients, scenarios)
	}
	client := fmt.Sprintf("%s/ui/clients/%d", base, clients[0].ID)

	// The condition, saved from the builder's form; then enable and assign.
	ok(t, post(t, c, client+"/condition", url.Values{
		"n.0.kind": {"group"}, "n.0.op": {"and"},
		"n.0.0.kind": {"header"}, "n.0.0.header": {"X-E2E-Client"}, "n.0.0.value": {"yes"},
	}), "save condition")
	ok(t, post(t, c, client+"/enabled", url.Values{"enabled": {"on"}}), "enable client")
	ok(t, post(t, c, fmt.Sprintf("%s/scenarios/%d", client, scenarios[0].ID), url.Values{"assigned": {"on"}}), "assign scenario")

	// As the client: the scenario applies on top of the upstream's answer.
	req, _ := http.NewRequest("GET", base+"/api/proxy/e2e/hello?x=1", nil)
	req.Header.Set("X-E2E-Client", "yes")
	req.Header.Set("traceparent", traceparent)
	resp, body := do(t, req)
	if resp.StatusCode != 418 || resp.Header.Get("X-E2E") != "yes" ||
		resp.Header.Get("X-Tmock-Status") != "mocked" || resp.Header.Get("X-Tmock-Client") != "e2e-client" ||
		resp.Header.Get("X-Tmock-Scenario") != "teapot" || !strings.Contains(body, `"path":"/hello"`) {
		t.Errorf("as the client: %d %v %s", resp.StatusCode, resp.Header, body)
	}

	// As anyone else: the upstream's answer, unchanged.
	req, _ = http.NewRequest("GET", base+"/api/proxy/e2e/hello", nil)
	resp, body = do(t, req)
	if resp.StatusCode != 200 || resp.Header.Get("X-Tmock-Status") != "proxied" || resp.Header.Get("X-E2E") != "" ||
		!strings.Contains(body, `"from":"upstream"`) {
		t.Errorf("as someone else: %d %v %s", resp.StatusCode, resp.Header, body)
	}

	// The proxy's request event reaches the collector, with the request's trace id.
	deadline := time.Now().Add(10 * time.Second)
	for !col.has("tmock.proxy.request", traceID) {
		if time.Now().After(deadline) {
			t.Fatalf("no tmock.proxy.request with trace id %s at the collector; got %v", traceID, col.events())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// build compiles cmd/tmock into a temporary directory. go test puts the go that runs
// it first on PATH.
func build(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "tmock")
	out, err := exec.Command("go", "build", "-o", bin, "../cmd/tmock").CombinedOutput()
	if err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

// command runs the binary in an empty directory, so that no .env is read, with env
// added to a minimal environment.
func command(bin string, env []string, args ...string) *exec.Cmd {
	cmd := exec.Command(bin, args...)
	cmd.Dir = os.TempDir()
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}, env...)
	return cmd
}

func run(t *testing.T, bin string, env []string, args ...string) {
	t.Helper()
	cmd := command(bin, env, args...)
	cmd.Dir = t.TempDir()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("tmock %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// serve starts `tmock serve`, waits until /status answers, and stops it gracefully when
// the test ends. Its output is shown if the test fails.
func serve(t *testing.T, bin string, env []string, port int) string {
	t.Helper()
	cmd := command(bin, env, "serve")
	cmd.Dir = t.TempDir()
	var out syncBuffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("tmock serve exited with %v", err)
			}
		case <-time.After(30 * time.Second):
			_ = cmd.Process.Kill()
			t.Error("tmock serve did not stop on SIGTERM")
		}
		if t.Failed() {
			t.Logf("tmock serve output:\n%s", out.String())
		}
	})
	base := "http://127.0.0.1:" + strconv.Itoa(port)
	deadline := time.Now().Add(15 * time.Second)
	for {
		resp, err := http.Get(base + "/status")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return base
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("tmock serve did not answer /status: %v\n%s", err, out.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func post(t *testing.T, c *http.Client, u string, form url.Values) *http.Response {
	t.Helper()
	resp, err := c.PostForm(u, form)
	if err != nil {
		t.Fatalf("POST %s: %v", u, err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(b))
	return resp
}

// ok fails the test unless resp is a success or a redirect (a form posted without htmx
// answers 303).
func ok(t *testing.T, resp *http.Response, what string) {
	t.Helper()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("%s: %d %s", what, resp.StatusCode, b)
	}
}

func getJSON(t *testing.T, c *http.Client, u string, v any) {
	t.Helper()
	resp, err := c.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("GET %s: %d", u, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		t.Fatalf("GET %s: %v", u, err)
	}
}

func do(t *testing.T, req *http.Request) (*http.Response, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatalf("%s %s: %v", req.Method, req.URL, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

// collector is a fake OTLP/HTTP collector: it keeps the event name and trace id of every
// log record it receives (OTLP JSON, spec §2.4.5).
type collector struct {
	mu   sync.Mutex
	seen []string // "<eventName> <traceId>"
}

func (c *collector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		ResourceLogs []struct {
			ScopeLogs []struct {
				LogRecords []struct {
					EventName string `json:"eventName"`
					TraceID   string `json:"traceId"`
				} `json:"logRecords"`
			} `json:"scopeLogs"`
		} `json:"resourceLogs"`
	}
	if r.URL.Path != "/v1/logs" || json.NewDecoder(r.Body).Decode(&payload) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	c.mu.Lock()
	for _, rl := range payload.ResourceLogs {
		for _, sl := range rl.ScopeLogs {
			for _, rec := range sl.LogRecords {
				c.seen = append(c.seen, rec.EventName+" "+rec.TraceID)
			}
		}
	}
	c.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte("{}"))
}

func (c *collector) has(event, trace string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.seen {
		if s == event+" "+trace {
			return true
		}
	}
	return false
}

func (c *collector) events() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.seen...)
}

// syncBuffer is a bytes.Buffer that the process's output and the test can share.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
