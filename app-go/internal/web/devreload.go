package web

import (
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
	"time"
)

// DevReloadPath is the live-reload stream of DEV_STATIC_DIR (development only).
const DevReloadPath = "/dev/reload"

// devPollInterval is how often the live reload looks at the static directory. Polling
// keeps it to the standard library (spec §3.1); a few hundred files are cheap to stat.
const devPollInterval = 250 * time.Millisecond

// devStaticFiles serves /static/ from dir on disk, uncached, so that a change to
// app.css or app.js shows on the next request without a rebuild. Like staticFiles, it
// lists no directories and hides vendor/VERSIONS.
func devStaticFiles(dir string) http.Handler {
	files := http.FileServerFS(os.DirFS(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "" || r.URL.Path == "vendor/VERSIONS" || strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		files.ServeHTTP(w, r)
	})
}

// devReload is the live-reload stream (server-sent events) that static/dev-reload.js
// listens to. It looks at dir every devPollInterval and, when files changed, sends the
// event "css" if they are all stylesheets (the page swaps its stylesheets in place) and
// "reload" otherwise (the page reloads). The stream ends with the request or when stop
// is closed.
func devReload(dir string, stop <-chan struct{}) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rc := http.NewResponseController(w)
		h := w.Header()
		h.Set("Content-Type", "text/event-stream")
		h.Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		// A comment, so that the browser sees the stream open at once.
		if _, err := fmt.Fprint(w, ": watching static files\n\n"); err != nil || rc.Flush() != nil {
			return
		}
		before := snapshot(dir)
		tick := time.NewTicker(devPollInterval)
		defer tick.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-stop:
				return
			case <-tick.C:
			}
			now := snapshot(dir)
			kind := changeKind(before, now)
			before = now
			if kind == "" {
				continue
			}
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %d\n\n", kind, time.Now().UnixMilli()); err != nil || rc.Flush() != nil {
				return
			}
		}
	})
}

// fileState is what snapshot records of a file: enough to see that it changed.
type fileState struct {
	mod  time.Time
	size int64
}

// snapshot records every file under dir. Unreadable entries are left out, so a file
// that is being replaced shows as changed on the next look.
func snapshot(dir string) map[string]fileState {
	files := map[string]fileState{}
	_ = fs.WalkDir(os.DirFS(dir), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			files[p] = fileState{mod: info.ModTime(), size: info.Size()}
		}
		return nil
	})
	return files
}

// changeKind compares two snapshots: "" when nothing changed, "css" when only
// stylesheets were added, changed or removed, "reload" otherwise.
func changeKind(before, after map[string]fileState) string {
	kind := ""
	note := func(p string) {
		if path.Ext(p) == ".css" {
			if kind == "" {
				kind = "css"
			}
			return
		}
		kind = "reload"
	}
	for p, a := range after {
		if b, ok := before[p]; !ok || b != a {
			note(p)
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			note(p)
		}
	}
	return kind
}
