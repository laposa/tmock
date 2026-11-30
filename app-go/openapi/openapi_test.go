package openapi_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/laposa/tmock/app-go/internal/api"
	"github.com/laposa/tmock/app-go/openapi"
)

// document is the part of an OpenAPI document the tests look at.
type document struct {
	OpenAPI string                                `json:"openapi"`
	Paths   map[string]map[string]json.RawMessage `json:"paths"`
}

type operation struct {
	OperationID string                     `json:"operationId"`
	Tags        []string                   `json:"tags"`
	Responses   map[string]json.RawMessage `json:"responses"`
	Parameters  []parameter                `json:"parameters"`
	RequestBody json.RawMessage            `json:"requestBody"`
}

type parameter struct {
	Ref  string `json:"$ref"`
	Name string `json:"name"`
	In   string `json:"in"`
}

var methods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

func parse(t *testing.T) document {
	t.Helper()
	var doc document
	if err := json.Unmarshal(openapi.Spec, &doc); err != nil {
		t.Fatalf("openapi.json: %v", err)
	}
	return doc
}

// documented returns the operations of doc as "GET /api/x" patterns, the form
// http.ServeMux patterns have.
func documented(doc document) []string {
	var out []string
	for path, item := range doc.Paths {
		for m := range item {
			if slices.Contains(methods, m) {
				out = append(out, strings.ToUpper(m)+" "+path)
			}
		}
	}
	slices.Sort(out)
	return out
}

// recorder is an api.Mux that only records the patterns.
type recorder []string

func (r *recorder) Handle(pattern string, _ http.Handler) { *r = append(*r, pattern) }

// registered returns every route of the REST API, as internal/server registers them, in
// the form routeKey gives, and a problem for each pattern it cannot compare.
func registered() (routes, problems []string) {
	var r recorder
	api.RegisterHealth(&r)
	api.New(nil, nil, nil).Register(&r) // registering touches none of the dependencies
	for _, pattern := range r {
		key, err := routeKey(pattern)
		if err != nil {
			problems = append(problems, err.Error())
			continue
		}
		routes = append(routes, key)
	}
	slices.Sort(routes)
	return routes, problems
}

var (
	restWildcard = regexp.MustCompile(`\{([^{}]+)\.\.\.\}`)
	methodToken  = regexp.MustCompile(`^[A-Z]+$`)
)

// routeKey turns an http.ServeMux pattern into the "METHOD /path" form of an OpenAPI
// operation: {name...} becomes {name} (OpenAPI has no rest wildcard) and {$} is dropped
// ("/x/{$}" is the path "/x/"). A pattern without a method, or with a host, has no single
// OpenAPI operation, so it is an error; the API registers neither.
func routeKey(pattern string) (string, error) {
	f := strings.Fields(pattern)
	switch {
	case len(f) == 1:
		return "", fmt.Errorf("route %q has no method; register it with one so that it can be documented", pattern)
	case len(f) != 2 || !methodToken.MatchString(f[0]):
		return "", fmt.Errorf("route %q is not a \"METHOD /path\" pattern", pattern)
	case !strings.HasPrefix(f[1], "/"):
		return "", fmt.Errorf("route %q has a host; OpenAPI paths cannot express it", pattern)
	}
	path := restWildcard.ReplaceAllString(strings.ReplaceAll(f[1], "{$}", ""), "{$1}")
	return f[0] + " " + path, nil
}

func TestRouteKey(t *testing.T) {
	for _, tc := range []struct{ pattern, want string }{
		{"GET /api/service/{path}", "GET /api/service/{path}"},
		{"GET  /api/x", "GET /api/x"},
		{"GET /api/files/{rest...}", "GET /api/files/{rest}"},
		{"GET /api/dir/{$}", "GET /api/dir/"},
		{"/api/x", ""},
		{"GET example.com/api/x", ""},
		{"get /api/x", ""},
	} {
		got, err := routeKey(tc.pattern)
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("routeKey(%q) = %q, %v; want %q", tc.pattern, got, err, tc.want)
		}
	}
}

// Spec §6.5: every registered API route appears in openapi.json, and vice versa.
func TestRouteCoverage(t *testing.T) {
	doc := documented(parse(t))
	routes, problems := registered()
	for _, p := range problems {
		t.Error(p)
	}
	if len(routes) == 0 {
		t.Fatal("no routes registered")
	}
	for _, r := range routes {
		if !slices.Contains(doc, r) {
			t.Errorf("route %q is not documented in openapi/openapi.json", r)
		}
	}
	for _, d := range doc {
		if !slices.Contains(routes, d) {
			t.Errorf("openapi/openapi.json documents %q, which is not a registered route", d)
		}
	}
}

var pathParam = regexp.MustCompile(`\{([^}]+)\}`)

// The document is well-formed enough for Swagger UI and for code generators: OpenAPI 3.1,
// unique operation ids, a tag and a success response per operation, every path
// parameter declared, and every $ref pointing at something that exists.
func TestDocumentIsConsistent(t *testing.T) {
	doc := parse(t)
	if !strings.HasPrefix(doc.OpenAPI, "3.1.") {
		t.Errorf("openapi = %q, want 3.1.x", doc.OpenAPI)
	}
	var raw map[string]any
	if err := json.Unmarshal(openapi.Spec, &raw); err != nil {
		t.Fatal(err)
	}

	ids := map[string]string{}
	for path, item := range doc.Paths {
		var shared []parameter
		if p, ok := item["parameters"]; ok {
			if err := json.Unmarshal(p, &shared); err != nil {
				t.Fatalf("%s parameters: %v", path, err)
			}
		}
		for m, rawOp := range item {
			if !slices.Contains(methods, m) {
				continue
			}
			where := strings.ToUpper(m) + " " + path
			var op operation
			if err := json.Unmarshal(rawOp, &op); err != nil {
				t.Fatalf("%s: %v", where, err)
			}
			if op.OperationID == "" {
				t.Errorf("%s: no operationId", where)
			} else if prev, dup := ids[op.OperationID]; dup {
				t.Errorf("%s: operationId %q is also used by %s", where, op.OperationID, prev)
			}
			ids[op.OperationID] = where
			if len(op.Tags) == 0 {
				t.Errorf("%s: no tags", where)
			}
			if !slices.ContainsFunc(keys(op.Responses), func(c string) bool { return c[0] == '2' }) {
				t.Errorf("%s: no 2xx response", where)
			}
			// Every body is read through the 10 MB limit, and every unsafe method passes
			// the cross-origin check (spec §6.2, §9.3).
			if op.RequestBody != nil && op.Responses["413"] == nil {
				t.Errorf("%s: takes a body but documents no 413", where)
			}
			if m != "get" && m != "head" && m != "options" && op.Responses["403"] == nil {
				t.Errorf("%s: documents no 403 (cross-origin requests are rejected)", where)
			}
			declared := map[string]bool{}
			for _, p := range append(shared, op.Parameters...) {
				name, in := p.Name, p.In
				if p.Ref != "" {
					name, in = resolveParam(t, raw, p.Ref)
				}
				if in == "path" {
					declared[name] = true
				}
			}
			for _, m := range pathParam.FindAllStringSubmatch(path, -1) {
				if !declared[m[1]] {
					t.Errorf("%s: path parameter %q is not declared", where, m[1])
				}
			}
		}
	}

	for _, ref := range refs(raw) {
		if lookup(raw, ref) == nil {
			t.Errorf("$ref %q points at nothing", ref)
		}
	}
}

func keys(m map[string]json.RawMessage) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func resolveParam(t *testing.T, raw map[string]any, ref string) (name, in string) {
	t.Helper()
	p, ok := lookup(raw, ref).(map[string]any)
	if !ok {
		t.Errorf("parameter $ref %q points at nothing", ref)
		return "", ""
	}
	name, _ = p["name"].(string)
	in, _ = p["in"].(string)
	return name, in
}

// refs returns every $ref in v.
func refs(v any) []string {
	var out []string
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			if s, ok := x.(string); ok && k == "$ref" {
				out = append(out, s)
			} else {
				out = append(out, refs(x)...)
			}
		}
	case []any:
		for _, x := range v {
			out = append(out, refs(x)...)
		}
	}
	return out
}

// lookup resolves a local JSON pointer such as #/components/schemas/User, or returns nil.
func lookup(root map[string]any, ref string) any {
	rest, ok := strings.CutPrefix(ref, "#/")
	if !ok {
		return nil
	}
	var cur any = root
	for _, part := range strings.Split(rest, "/") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[strings.NewReplacer("~1", "/", "~0", "~").Replace(part)]
	}
	return cur
}

func serve(t *testing.T, production bool, target string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	openapi.Register(mux, production)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", target, nil))
	return rec
}

var inlineScript = regexp.MustCompile(`(?s)<script>(.*?)</script>`)

// The page loads Swagger UI from the pinned CDN files with SRI, and its CSP allows exactly
// those files and its own inline script (spec §9.4).
func TestSwaggerPage(t *testing.T) {
	rec := serve(t, false, "/swagger")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("status %d, Content-Type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	body := rec.Body.String()
	csp := rec.Header().Get("Content-Security-Policy")
	if csp != openapi.CSP {
		t.Errorf("CSP %q, want openapi.CSP", csp)
	}
	base := "https://cdn.jsdelivr.net/npm/swagger-ui-dist@" + openapi.SwaggerUIVersion + "/"
	for _, f := range []string{"swagger-ui-bundle.js", "swagger-ui.css"} {
		if !regexp.MustCompile(regexp.QuoteMeta(base+f) + `" integrity="sha384-[A-Za-z0-9+/=]{64}" crossorigin="anonymous"`).MatchString(body) {
			t.Errorf("page does not load %s with SRI", f)
		}
	}
	m := inlineScript.FindAllStringSubmatch(body, -1)
	if len(m) != 1 {
		t.Fatalf("%d inline scripts, want 1", len(m))
	}
	// Recompute the hash from the page as served, as a browser does.
	if want := "'" + sha256CSP(m[0][1]) + "'"; !strings.Contains(csp, want) {
		t.Errorf("CSP %q lacks the inline script's hash %s", csp, want)
	}
	for _, want := range []string{
		"script-src 'self' " + base + "swagger-ui-bundle.js 'sha256-",
		"style-src 'self' " + base + "swagger-ui.css",
		"script-src-attr 'none'", "object-src 'none'", "default-src 'self'", "frame-ancestors 'self'",
	} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP %q lacks %q", csp, want)
		}
	}
	if strings.Contains(csp, "unsafe") || strings.Contains(csp, "upgrade-insecure-requests") {
		t.Errorf("CSP %q", csp)
	}
	if got := serve(t, true, "/swagger").Header().Get("Content-Security-Policy"); got != openapi.CSP+"; upgrade-insecure-requests" {
		t.Errorf("production CSP %q", got)
	}
}

func TestSpecServed(t *testing.T) {
	rec := serve(t, false, "/swagger/openapi.json")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("status %d, Content-Type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if rec.Body.String() != string(openapi.Spec) {
		t.Error("body is not openapi.json")
	}
}

func sha256CSP(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
}
