package web

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestChangeKind(t *testing.T) {
	t0 := time.Unix(1, 0)
	base := map[string]fileState{"app.css": {t0, 1}, "app.js": {t0, 1}}
	with := func(p string, st fileState) map[string]fileState {
		m := map[string]fileState{}
		for k, v := range base {
			m[k] = v
		}
		m[p] = st
		return m
	}
	cases := []struct {
		name  string
		after map[string]fileState
		want  string
	}{
		{"nothing", base, ""},
		{"css changed", with("app.css", fileState{t0.Add(time.Second), 1}), "css"},
		{"css grew", with("app.css", fileState{t0, 2}), "css"},
		{"css added", with("extra.css", fileState{t0, 1}), "css"},
		{"js changed", with("app.js", fileState{t0, 9}), "reload"},
		{"image added", with("logo.svg", fileState{t0, 1}), "reload"},
		{"js removed", map[string]fileState{"app.css": {t0, 1}}, "reload"},
	}
	for _, tc := range cases {
		if got := changeKind(base, tc.after); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

// The stream says "css" for a stylesheet change, "reload" for anything else, and ends
// when stop is closed.
func TestDevReloadStream(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("app.css", "a{}")
	write("app.js", "1")
	stop := make(chan struct{})
	srv := httptest.NewServer(devReload(dir, stop))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("Content-Type %q", ct)
	}
	events := make(chan string)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if ev, ok := strings.CutPrefix(sc.Text(), "event: "); ok {
				events <- ev
			}
		}
		close(events)
	}()
	next := func() string {
		t.Helper()
		select {
		case ev, ok := <-events:
			if !ok {
				return "(closed)"
			}
			return ev
		case <-time.After(5 * time.Second):
			t.Fatal("no event")
			return ""
		}
	}

	time.Sleep(2 * devPollInterval) // the first snapshot is taken
	write("app.css", "a{color:red}")
	if ev := next(); ev != "css" {
		t.Errorf("after a CSS change: %q", ev)
	}
	write("app.js", "22")
	if ev := next(); ev != "reload" {
		t.Errorf("after a JS change: %q", ev)
	}
	close(stop)
	if ev := next(); ev != "(closed)" {
		t.Errorf("after stop: %q", ev)
	}
}

// From disk, uncached, so an edit shows at once; no listings, no VERSIONS.
func TestDevStaticFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.css"), []byte("a{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "vendor"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "vendor", "VERSIONS"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := http.StripPrefix("/static/", devStaticFiles(dir))
	get := func(p string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", p, nil))
		return rec
	}
	if rec := get("/static/app.css"); rec.Code != 200 || rec.Body.String() != "a{}" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("app.css: %d %q %v", rec.Code, rec.Body.String(), rec.Header())
	}
	if err := os.WriteFile(filepath.Join(dir, "app.css"), []byte("b{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rec := get("/static/app.css"); rec.Body.String() != "b{}" {
		t.Errorf("after an edit: %q", rec.Body.String())
	}
	for _, p := range []string{"/static/vendor/VERSIONS", "/static/vendor/", "/static/"} {
		if rec := get(p); rec.Code != 404 {
			t.Errorf("%s: %d", p, rec.Code)
		}
	}
}
