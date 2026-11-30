package legacyimport

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/laposa/tmock/app-go/internal/app"
	"github.com/laposa/tmock/app-go/internal/condition"
	"github.com/laposa/tmock/app-go/internal/expr"
	"github.com/laposa/tmock/app-go/internal/liquid"
	"github.com/laposa/tmock/app-go/internal/logx"
	"github.com/laposa/tmock/app-go/internal/store"
)

// Entity types of an Issue, as tmock.entity.type has them.
const (
	EntityService    = logx.EntityService
	EntityScenario   = logx.EntityScenario
	EntityClient     = logx.EntityClient
	EntityAssignment = "assignment" // a client's scenario assignment
)

// Issue is one thing the import could not take over as it was (spec §13.1). LegacyID is
// the legacy id (a service's path); Reason says what was wrong and what the import did.
type Issue struct {
	Entity   string
	LegacyID string
	Reason   string
}

// maxName is the length limit of service, scenario and client names (spec §6.4).
const maxName = 255

// Convert maps l to what tmock stores (spec §13.1) and lists every change that is more
// than normalisation. It never fails: what cannot be imported as it is gets fixed,
// dropped or left out, and is reported. The result passes the same checks as the REST
// API, except that a template that does not parse is kept as written.
func Convert(l Legacy) (store.ImportData, []Issue) {
	c := converter{}
	services := c.services(l.Services)
	scenarios := c.scenarios(l.Scenarios, services)
	clients := c.clients(l.Clients)
	assignments := c.assignments(l.Assignments, scenarios, clients)

	var d store.ImportData
	for _, s := range l.Services {
		if f, ok := services[s.Path]; ok {
			d.Services = append(d.Services, f)
		}
	}
	for _, s := range l.Scenarios {
		if sc, ok := scenarios[s.ID]; ok {
			d.Scenarios = append(d.Scenarios, sc)
		}
	}
	for _, cl := range l.Clients {
		if ic, ok := clients[cl.ID]; ok {
			d.Clients = append(d.Clients, ic)
		}
	}
	d.Assignments = assignments
	return d, c.issues
}

type converter struct {
	issues []Issue
}

func (c *converter) add(entity, id, format string, args ...any) {
	c.issues = append(c.issues, Issue{Entity: entity, LegacyID: id, Reason: fmt.Sprintf(format, args...)})
}

// services keeps the services that are valid tmock services, by path. A path or upstream
// URL cannot be repaired without changing what the service is, so an invalid one leaves
// the service out, with its scenarios.
func (c *converter) services(in []Service) map[string]store.ServiceFields {
	out := map[string]store.ServiceFields{}
	taken := map[string]bool{}
	// Paths without white space first: when " a" and "a" both exist, "a" keeps its path.
	in = slices.Clone(in)
	slices.SortStableFunc(in, func(a, b Service) int {
		return cmpBool(strings.TrimSpace(a.Path) != a.Path, strings.TrimSpace(b.Path) != b.Path)
	})
	for _, s := range in {
		f := store.ServiceFields{
			Path:        strings.TrimSpace(s.Path),
			Name:        strings.TrimSpace(s.Name),
			UpstreamURL: strings.TrimSpace(s.UpstreamURL),
		}
		if f.Name == "" || utf8.RuneCountInString(f.Name) > maxName {
			c.add(EntityService, s.Path, "the name %q is not 1–%d characters; the path is used as the name", s.Name, maxName)
			f.Name = f.Path
		}
		if err := app.CheckService(f); err != nil {
			c.add(EntityService, s.Path, "not imported, with its scenarios: %s", details(err))
			continue
		}
		if taken[f.Path] {
			c.add(EntityService, s.Path, "not imported, with its scenarios: another service already has the path %q", f.Path)
			continue
		}
		taken[f.Path] = true
		if f.Path != s.Path {
			c.add(EntityService, s.Path, "the path had white space around it; imported as %q", f.Path)
		}
		out[s.Path] = f // keyed by the path as stored, which the scenarios refer to
	}
	return out
}

// scenarios converts the scenarios of the imported services, by legacy id.
func (c *converter) scenarios(in []Scenario, services map[string]store.ServiceFields) map[int64]store.ImportScenario {
	out := map[int64]store.ImportScenario{}
	names := map[[2]string]bool{} // service path, name: taken
	for _, s := range in {
		id := strconv.FormatInt(s.ID, 10)
		svc, ok := services[s.Service]
		if !ok {
			c.add(EntityScenario, id, "not imported: its service %q is not imported", s.Service)
			continue
		}
		name := strings.TrimSpace(s.Name)
		if name == "" || utf8.RuneCountInString(name) > maxName {
			c.add(EntityScenario, id, "not imported: the name %q is not 1–%d characters", s.Name, maxName)
			continue
		}
		f := store.ScenarioFields{SkipProxy: s.SkipProxy}
		f.RequestMethod = blankToNil(s.RequestMethod, func(m string) string { return strings.ToUpper(strings.TrimSpace(m)) })
		if m := f.RequestMethod; m != nil && !slices.Contains(app.RequestMethods, *m) {
			c.add(EntityScenario, id, "not imported: the request method %q is not one of %s", *m, strings.Join(app.RequestMethods, ", "))
			continue
		}
		taken := func(n string) bool { return names[[2]string{svc.Path, n}] }
		if taken(name) {
			renamed := uniqueName(name, s.ID, taken)
			c.add(EntityScenario, id, "service %q already has a scenario named %q; imported as %q", svc.Path, name, renamed)
			name = renamed
		}
		names[[2]string{svc.Path, name}] = true
		f.Name = name
		f.RequestPath = blankToNil(s.RequestPath, func(p string) string { return strings.Trim(strings.TrimSpace(p), "/") })
		f.RequestCondition = blankToNil(s.RequestCondition, strings.TrimSpace)
		if rc := f.RequestCondition; rc != nil {
			if _, err := expr.Parse(*rc); err != nil {
				// Only where: the text, and the parser's message quoting it, may hold
				// header values or other secrets, and the report is logged (spec §2.4.3).
				c.add(EntityScenario, id, "the request condition does not parse (error at %s); imported without a request condition", position(err))
				f.RequestCondition = nil
			}
		}
		if code := s.ResponseCode; code != nil && *code != 0 {
			if *code < 100 || *code > 599 {
				c.add(EntityScenario, id, "the response code %d is not 100–599; imported without a response code", *code)
			} else {
				f.ResponseCode = code
			}
		}
		f.ResponseHeaders = c.headers(id, s.ResponseHeaders)
		f.ResponseBody = blankToNil(s.ResponseBody, func(b string) string { return b })
		if b := f.ResponseBody; b != nil && liquid.IsTemplate(*b) {
			if _, err := liquid.ParseBody(*b); err != nil {
				// Only where: bodies are never logged (spec §2.4.3).
				c.add(EntityScenario, id, "the response body template does not parse (error at %s); imported as it is", position(err))
			}
		}
		if f.SkipProxy && f.ResponseBody == nil {
			c.add(EntityScenario, id, "skipProxy is set but there is no response body; imported with skipProxy off")
			f.SkipProxy = false
		}
		out[s.ID] = store.ImportScenario{LegacyID: s.ID, Service: svc.Path, Fields: f}
	}
	return out
}

// headers converts response headers: string and null values are kept; a header that
// tmock would refuse (no name, an invalid name, a header tmock sets itself, a value with a
// line break, a second spelling of a name) is dropped. Other JSON values become their
// JSON text.
func (c *converter) headers(id string, raw json.RawMessage) map[string]*string {
	if raw == nil || string(bytes.TrimSpace(raw)) == "null" {
		return nil
	}
	var in map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // numbers keep their digits
	if err := dec.Decode(&in); err != nil || in == nil {
		c.add(EntityScenario, id, "the response headers are not a JSON object; imported without response headers")
		return nil
	}
	names := make([]string, 0, len(in))
	for n := range in {
		names = append(names, n)
	}
	sort.Strings(names)
	out := map[string]*string{}
	seen := map[string]string{}
	for _, n := range names {
		var val *string
		switch v := in[n].(type) {
		case nil:
		case string:
			val = &v
		default:
			b, _ := json.Marshal(v)
			s := string(b)
			// The value is not in the reason: header values are never logged (spec §2.4.3).
			c.add(EntityScenario, id, "the value of header %q is not a string; imported as its JSON text", n)
			val = &s
		}
		if msg := app.HeaderProblem(n, val); msg != "" {
			c.add(EntityScenario, id, "response header dropped: %s", msg)
			continue
		}
		canon := http.CanonicalHeaderKey(n)
		if prev, dup := seen[canon]; dup {
			c.add(EntityScenario, id, "response header %q dropped: %q is the same header", n, prev)
			continue
		}
		seen[canon] = n
		out[n] = val
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// clients converts the clients, by legacy id.
func (c *converter) clients(in []Client) map[int64]store.ImportClient {
	out := map[int64]store.ImportClient{}
	names := map[string]bool{}
	tokens := map[string]int64{} // token → legacy id of the client that has it
	for _, cl := range in {
		id := strconv.FormatInt(cl.ID, 10)
		name := strings.TrimSpace(cl.Name)
		if name == "" || utf8.RuneCountInString(name) > maxName {
			fallback := fmt.Sprintf("Legacy client %d", cl.ID)
			c.add(EntityClient, id, "the name %q is not 1–%d characters; imported as %q", cl.Name, maxName, fallback)
			name = fallback
		}
		if names[name] {
			renamed := uniqueName(name, cl.ID, func(n string) bool { return names[n] })
			c.add(EntityClient, id, "a client named %q already exists; imported as %q", name, renamed)
			name = renamed
		}
		names[name] = true

		cond, problems := convertCondition(cl.Condition)
		for _, p := range problems {
			c.add(EntityClient, id, "condition: %s", p)
		}
		enabled := cl.Enabled
		if enabled && len(problems) > 0 {
			c.add(EntityClient, id, "imported disabled, because its condition had to be changed")
			enabled = false
		} else if enabled && condition.Empty(cond) {
			c.add(EntityClient, id, "imported disabled: it has no condition, and a client needs one to be enabled")
			enabled = false
		}
		f := store.ClientFields{Name: name, Enabled: enabled}
		if cond != nil {
			if p := condition.Validate(cond); len(p) > 0 { // convertCondition only builds valid nodes
				panic(fmt.Sprintf("legacyimport: client %d: converted condition is invalid: %v", cl.ID, p))
			}
			f.Condition, _ = json.Marshal(cond)
		}

		ic := store.ImportClient{LegacyID: cl.ID, Fields: f}
		if cl.Token != nil && *cl.Token != "" {
			if other, dup := tokens[*cl.Token]; dup {
				c.add(EntityClient, id, "has the same token as client %d; imported without a token", other)
			} else {
				tokens[*cl.Token] = cl.ID
				ic.TokenHash = app.TokenHash(*cl.Token)
			}
		}
		out[cl.ID] = ic
	}
	return out
}

// assignments keeps the assignments whose client and scenario are both imported.
func (c *converter) assignments(in []Assignment, scenarios map[int64]store.ImportScenario, clients map[int64]store.ImportClient) []store.ImportAssignment {
	var out []store.ImportAssignment
	seen := map[Assignment]bool{}
	for _, a := range in {
		_, okS := scenarios[a.ScenarioID]
		_, okC := clients[a.ClientID]
		if !okS || !okC || seen[a] {
			if !seen[a] {
				c.add(EntityAssignment, fmt.Sprintf("%d/%d", a.ClientID, a.ScenarioID),
					"not imported: scenario %d of client %d is not imported", a.ScenarioID, a.ClientID)
			}
			continue
		}
		seen[a] = true
		out = append(out, store.ImportAssignment{ClientID: a.ClientID, ScenarioID: a.ScenarioID})
	}
	return out
}

// blankToNil normalises a nullable text column: NULL and "" (after norm) are nil.
func blankToNil(s *string, norm func(string) string) *string {
	if s == nil {
		return nil
	}
	v := norm(*s)
	if v == "" {
		return nil
	}
	return &v
}

// details turns a validation error of app into "field: message; …".
func details(err error) string {
	e, ok := err.(*app.Error)
	if !ok || len(e.Details) == 0 {
		return err.Error()
	}
	keys := make([]string, 0, len(e.Details))
	for k := range e.Details {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + " " + e.Details[k]
	}
	return strings.Join(parts, "; ")
}

// uniqueName returns name with " (legacy <id>)" appended, shortened so that the result
// stays within maxName characters, and with a counter added until taken says it is free.
func uniqueName(name string, id int64, taken func(string) bool) string {
	for i := 1; ; i++ {
		suffix := fmt.Sprintf(" (legacy %d)", id)
		if i > 1 {
			suffix = fmt.Sprintf(" (legacy %d, %d)", id, i)
		}
		base := []rune(name)
		if keep := maxName - utf8.RuneCountInString(suffix); len(base) > keep {
			base = base[:keep]
		}
		if n := strings.TrimSpace(string(base)) + suffix; !taken(n) {
			return n
		}
	}
}

// position is where a parse error is ("line 2, column 7"), without its message, which
// may quote the text.
func position(err error) string {
	var e1 *expr.Error
	var e2 *liquid.Error
	switch {
	case errors.As(err, &e1):
		return fmt.Sprintf("line %d, column %d", e1.Line, e1.Column)
	case errors.As(err, &e2):
		return fmt.Sprintf("line %d, column %d", e2.Line, e2.Column)
	}
	return "an unknown position"
}

func cmpBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}
