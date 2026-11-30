package legacyimport_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/laposa/tmock/app-go/internal/app"
	"github.com/laposa/tmock/app-go/internal/db/dbtest"
	"github.com/laposa/tmock/app-go/internal/legacyimport"
	"github.com/laposa/tmock/app-go/internal/liquid"
	"github.com/laposa/tmock/app-go/internal/logx"
	"github.com/laposa/tmock/app-go/internal/logx/logxtest"
	"github.com/laposa/tmock/app-go/internal/store"
)

var update = flag.Bool("update", false, "rewrite testdata/awkward.report")

// setup returns the legacy database and the target, both on one fresh, migrated schema:
// the legacy tables (mp_*) and the given files next to tmock's. One schema per test,
// because dbtest caps the schemas a package holds at once, and a test waiting for a
// second one while holding the first can deadlock with the others.
func setup(t *testing.T, files ...string) (legacy, target *sql.DB) {
	t.Helper()
	pool := dbtest.Migrated(t)
	for _, f := range append([]string{"testdata/legacy-schema.sql"}, files...) {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(string(b)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	return pool, pool
}

func discard() *slog.Logger { return slog.New(slog.DiscardHandler) }

func count(t *testing.T, pool *sql.DB, table string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// The legacy app's own test seed (api/database/test-seed.sql) imports without issues, its
// Liquid templates included.
func TestImportTestSeed(t *testing.T) {
	t.Parallel()
	legacy, target := setup(t, "testdata/test-seed.sql")

	res, err := legacyimport.Run(context.Background(), legacy, store.NewImporter(target), false, discard())
	if err != nil {
		t.Fatal(err)
	}
	want := legacyimport.Counts{Services: 5, Scenarios: 29}
	if res.Read != want || res.Imported != want || len(res.Issues) != 0 {
		t.Errorf("read %v, imported %v, issues %v", res.Read, res.Imported, res.Issues)
	}
	if count(t, target, "services") != 5 || count(t, target, "scenarios") != 29 {
		t.Errorf("target has %d services, %d scenarios", count(t, target, "services"), count(t, target, "scenarios"))
	}
	rows, err := target.Query(`SELECT name, response_body FROM scenarios WHERE response_body LIKE '<\% TEMPLATE%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	templates := 0
	for rows.Next() {
		var name, body string
		if err := rows.Scan(&name, &body); err != nil {
			t.Fatal(err)
		}
		if _, err := liquid.ParseBody(body); err != nil {
			t.Errorf("template of %s: %v", name, err)
		}
		templates++
	}
	if templates == 0 {
		t.Error("no templates imported")
	}
}

// A hand-made fixture with every awkward case (testdata/awkward.sql): the report, and what
// is stored. testdata/awkward.report is the expected report; go test -update rewrites it.
func TestImportAwkward(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	legacy, target := setup(t, "testdata/awkward.sql")

	res, err := legacyimport.Run(ctx, legacy, store.NewImporter(target), false, discard())
	if err != nil {
		t.Fatal(err)
	}
	var report bytes.Buffer
	if err := legacyimport.WriteReport(&report, res); err != nil {
		t.Fatal(err)
	}
	if *update {
		if err := os.WriteFile("testdata/awkward.report", report.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile("testdata/awkward.report")
	if err != nil {
		t.Fatal(err)
	}
	if report.String() != string(want) {
		t.Errorf("report:\n%s\nwant (testdata/awkward.report):\n%s", report.String(), want)
	}

	// Services: the trimmed path, the path as a missing name.
	if got := column(t, target, `SELECT path || '=' || name FROM services ORDER BY id`); !slices.Equal(got, []string{"noname=noname", "ok=OK", "spaced=Spaced"}) {
		t.Errorf("services %v", got)
	}

	// Scenarios: normalised values; a header map with what survived.
	var method, path string
	var code int
	var headers []byte
	err = target.QueryRow(`SELECT request_method, request_path, response_code, response_headers FROM scenarios WHERE name = 'normalise'`).
		Scan(&method, &path, &code, &headers)
	if err != nil {
		t.Fatal(err)
	}
	var h map[string]*string
	_ = json.Unmarshal(headers, &h)
	if method != "GET" || path != "a/b" || code != 201 || len(h) != 3 || *h["X-A"] != "1" || *h["X-Num"] != "5" || h["X-Null"] != nil {
		t.Errorf("normalise: %s %s %d %s", method, path, code, headers)
	}
	if got := column(t, target, `SELECT name FROM scenarios WHERE request_method IS NULL AND request_path IS NULL
		AND request_condition IS NULL AND response_code IS NULL AND response_headers IS NULL AND response_body IS NULL
		AND NOT skip_proxy AND name = 'empty-strings'`); len(got) != 1 {
		t.Error("empty-strings: empty strings, 0 and {} must all be NULL")
	}
	if got := column(t, target, `SELECT name FROM scenarios WHERE skip_proxy ORDER BY id`); !slices.Equal(got, []string{"template-ok", "template-bad"}) {
		t.Errorf("skip_proxy scenarios %v", got)
	}
	if got := column(t, target, `SELECT response_body FROM scenarios WHERE name = 'template-bad'`); !slices.Equal(got, []string{"<% TEMPLATE: LiquidJS %>{% if %}"}) {
		t.Errorf("template-bad body %q, want it unchanged", got)
	}
	if got := column(t, target, `SELECT request_condition FROM scenarios WHERE request_condition IS NOT NULL`); !slices.Equal(got, []string{`$request.query.page > "1"`}) {
		t.Errorf("request conditions %q", got)
	}

	// Clients: enabled only where nothing had to change; conditions as tmock stores them.
	if got := column(t, target, `SELECT name FROM clients WHERE enabled ORDER BY id`); !slices.Equal(got, []string{"plain", "spaced-ip"}) {
		t.Errorf("enabled clients %v", got)
	}
	if got := column(t, target, `SELECT condition::text FROM clients WHERE name = 'multi'`); !slices.Equal(got,
		[]string{`{"and": [{"ip": "10.0.0.2"}, {"headerMatch": {"value": "y", "header": "X-A"}}], "not": true}`}) {
		t.Errorf("multi condition %v", got)
	}

	// The legacy token works with tmock: it is stored hashed, for the client that had it.
	clients := store.NewClients(target)
	id, err := clients.FindByTokenHash(ctx, app.TokenHash("tmck_legacy-token-one"))
	if err != nil {
		t.Fatal(err)
	}
	if c, _ := clients.Get(ctx, id); c.Name != "plain" {
		t.Errorf("token belongs to %q", c.Name)
	}
	if got := column(t, target, `SELECT name FROM clients WHERE token_hash IS NOT NULL`); len(got) != 1 {
		t.Errorf("clients with a token: %v", got)
	}
	var plain bool
	_ = target.QueryRow(`SELECT EXISTS (SELECT 1 FROM clients WHERE token_hash = convert_to('tmck_legacy-token-one', 'UTF8'))`).Scan(&plain)
	if plain {
		t.Error("the token is stored in plain text")
	}

	// Assignments, by the new ids.
	if got := column(t, target, `SELECT c.name || '/' || s.name FROM client_scenarios cs JOIN clients c ON c.id = cs.client_id
		JOIN scenarios s ON s.id = cs.scenario_id ORDER BY s.id`); !slices.Equal(got, []string{"plain/empty-strings", "plain/normalise"}) {
		t.Errorf("assignments %v", got)
	}

	// Users and options are not imported; the legacy database is unchanged.
	if count(t, target, "users") != 0 {
		t.Error("users were imported")
	}
	if count(t, legacy, "mp_clients") != 11 || count(t, legacy, "mp_users") != 1 {
		t.Error("the legacy database changed")
	}
}

// --dry-run writes nothing; a real run refuses a target that is not empty, while a dry
// run only says so. Users in the target do not count.
func TestDryRunAndSecondRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	legacy, target := setup(t, "testdata/awkward.sql")
	if _, err := target.Exec(`INSERT INTO users (name, email, password_hash, admin) VALUES ('Ann', 'ann@example.com', 'x', true)`); err != nil {
		t.Fatal(err)
	}
	imp := store.NewImporter(target)

	res, err := legacyimport.Run(ctx, legacy, imp, true, discard())
	if err != nil {
		t.Fatal(err)
	}
	if !res.DryRun || !res.TargetEmpty || res.Imported.Scenarios != 12 {
		t.Errorf("dry run result %+v", res)
	}
	for _, table := range []string{"services", "scenarios", "clients", "client_scenarios"} {
		if n := count(t, target, table); n != 0 {
			t.Errorf("dry run wrote %d rows to %s", n, table)
		}
	}

	if _, err := legacyimport.Run(ctx, legacy, imp, false, discard()); err != nil {
		t.Fatal(err)
	}
	before := count(t, target, "scenarios")
	if _, err := legacyimport.Run(ctx, legacy, imp, false, discard()); !errors.Is(err, store.ErrNotEmpty) {
		t.Errorf("second run: %v, want ErrNotEmpty", err)
	}
	if count(t, target, "scenarios") != before {
		t.Error("the second run wrote")
	}
	res, err = legacyimport.Run(ctx, legacy, imp, true, discard())
	if err != nil || res.TargetEmpty {
		t.Errorf("dry run on a full target: %+v, %v", res, err)
	}
}

// One transaction: a write that fails half-way leaves nothing behind.
func TestImportRollsBack(t *testing.T) {
	t.Parallel()
	target := dbtest.Migrated(t)
	imp := store.NewImporter(target)
	err := imp.Import(context.Background(), store.ImportData{
		Services:  []store.ServiceFields{{Path: "svc", Name: "Svc", UpstreamURL: "http://u.test"}},
		Scenarios: []store.ImportScenario{{LegacyID: 1, Service: "svc", Fields: store.ScenarioFields{Name: "s"}}},
		// Same name twice: the second insert violates the unique constraint.
		Clients: []store.ImportClient{{LegacyID: 1, Fields: store.ClientFields{Name: "c"}}, {LegacyID: 2, Fields: store.ClientFields{Name: "c"}}},
	})
	if err == nil || !errors.Is(err, store.ErrUnique) {
		t.Errorf("err = %v, want ErrUnique", err)
	}
	if ok, _ := imp.Empty(context.Background()); !ok {
		t.Error("a failed import left rows behind")
	}
}

// The log events of spec §2.4.2: tmock.import.issue per issue, tmock.import.finished.
func TestImportEvents(t *testing.T) {
	t.Parallel()
	legacy, target := setup(t, "testdata/awkward.sql")
	logs, logger := logxtest.New()

	res, err := legacyimport.Run(context.Background(), legacy, store.NewImporter(target), true, logger)
	if err != nil {
		t.Fatal(err)
	}
	issues := logs.Events(logx.EventImportIssue)
	if len(issues) != len(res.Issues) {
		t.Fatalf("%d issue events for %d issues", len(issues), len(res.Issues))
	}
	first := issues[0]
	if first.Level != slog.LevelWarn || first.Attrs[logx.AttrEntityType] != "service" || first.Attrs[logx.AttrLegacyID] != "bad/path" ||
		!strings.HasPrefix(first.Attrs[logx.AttrImportReason], "not imported, with its scenarios") {
		t.Errorf("issue event %+v", first)
	}
	fin := logs.Events(logx.EventImportFinished)
	if len(fin) != 1 {
		t.Fatalf("%d finished events", len(fin))
	}
	want := map[string]string{
		logx.AttrImportDryRun: "true", logx.AttrImportServices: "3", logx.AttrImportScenarios: "12",
		logx.AttrImportClients: "11", logx.AttrImportIssues: "35",
	}
	for k, v := range want {
		if fin[0].Attrs[k] != v {
			t.Errorf("finished %s = %q, want %q", k, fin[0].Attrs[k], v)
		}
	}
	if fin[0].Level != slog.LevelInfo {
		t.Errorf("finished level %v", fin[0].Level)
	}
	// Tokens are secrets (spec §2.4.3): never in the log.
	for _, r := range logs.All() {
		if strings.Contains(r.Text(), "tmck_legacy-token-one") {
			t.Errorf("token logged: %s", r.Text())
		}
	}
}

func column(t *testing.T, pool *sql.DB, q string) []string {
	t.Helper()
	rows, err := pool.Query(q)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}
