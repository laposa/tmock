package legacyimport

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/laposa/tmock/app-go/internal/store"
)

// Spec §13.1: legacy client conditions become valid tmock conditions. The legacy app took
// the first present predicate of a node (truthy in JavaScript); tmock needs exactly one.
func TestConvertCondition(t *testing.T) {
	cases := []struct {
		name, in, want string
		problems       []string // substrings, in order
	}{
		{"null", `null`, `null`, nil},
		{"one predicate", `{"ip": "10.0.0.1"}`, `{"ip":"10.0.0.1"}`, nil},
		{"not false is dropped", `{"or": [{"ip": "10.0.0.1"}], "not": false}`, `{"or":[{"ip":"10.0.0.1"}]}`, nil},
		{"ip trimmed", `{"ip": " ::1 "}`, `{"ip":"::1"}`, nil},
		{"empty strings are absent", `{"ip": "", "cidr": "10.0.0.0/8"}`, `{"cidr":"10.0.0.0/8"}`, nil},
		{"empty list kept", `{"and": []}`, `{"and":[]}`, nil},
		{"nested", `{"and": [{"or": [{"headerMatch": {"header": "X", "value": "1"}}]}, {"not": true, "cidr": "10.0.0.0/8"}]}`,
			`{"and":[{"or":[{"headerMatch":{"header":"X","value":"1"}}]},{"not":true,"cidr":"10.0.0.0/8"}]}`, nil},
		{"several predicates", `{"not": true, "headerRegex": {"header": "X", "value": "a+"}, "ip": "10.0.0.1"}`,
			`{"and":[{"ip":"10.0.0.1"},{"headerRegex":{"header":"X","value":"a+"}}],"not":true}`,
			[]string{"root node has 2 predicates (ip, headerRegex); the legacy app used only ip"}},
		{"no predicate", `{"not": true}`, `null`, []string{"root node has no predicate; dropped"}},
		{"no predicate in a list", `{"or": [{}, {"ip": "10.0.0.1"}]}`, `{"or":[{"ip":"10.0.0.1"}]}`,
			[]string{"or[0] has no predicate; dropped"}},
		{"bad regex", `{"headerRegex": {"header": "X", "value": "(?=a)"}}`, `null`,
			[]string{"headerRegex.value is not a valid RE2 regular expression (invalid or unsupported Perl syntax); dropped"}},
		{"bad ip in and", `{"and": [{"ip": "1.2.3"}, {"ip": "10.0.0.1"}]}`, `{"and":[{"ip":"10.0.0.1"}]}`,
			[]string{"and[0].ip must be an IPv4 or IPv6 address; dropped"}},
		{"ip with zone", `{"ip": "fe80::1%eth0"}`, `null`, []string{"ip must be an IPv4 or IPv6 address"}},
		{"bad cidr", `{"cidr": "10.0.0.0/40"}`, `null`, []string{"cidr must be a CIDR prefix"}},
		{"long header", `{"headerMatch": {"header": "` + strings.Repeat("h", 256) + `", "value": "v"}}`, `null`,
			[]string{"headerMatch.header must be 1–255 characters; dropped"}},
		{"list left empty", `{"or": [{"ip": "x"}]}`, `null`,
			[]string{"or[0].ip must be", "or has no condition left; dropped"}},
		{"the used predicate invalid", `{"ip": "x", "cidr": "10.0.0.0/8", "not": true}`, `{"not":true,"cidr":"10.0.0.0/8"}`,
			[]string{"ip must be", "the legacy app used only ip, which is dropped, so cidr is used instead"}},
		{"another predicate invalid", `{"ip": "10.0.0.1", "cidr": "x"}`, `{"ip":"10.0.0.1"}`,
			[]string{"cidr must be", "the legacy app used only ip, and so does tmock"}},
		{"wrong types", `{"or": {"ip": "10.0.0.1"}}`, `null`, []string{"or is not a list; dropped"}},
		{"header not an object", `{"headerMatch": "X"}`, `null`, []string{"headerMatch is not an object"}},
		{"unknown field", `{"ip": "10.0.0.1", "port": 80}`, `{"ip":"10.0.0.1"}`, []string{`unknown field "port" ignored`}},
		{"not an object", `[1]`, `null`, []string{"root node is not an object"}},
		{"not JSON", `{`, `null`, []string{"is not valid JSON"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, problems := convertCondition(json.RawMessage(tc.in))
			got, _ := json.Marshal(c)
			if string(got) != tc.want {
				t.Errorf("condition %s, want %s", got, tc.want)
			}
			if len(problems) != len(tc.problems) {
				t.Fatalf("problems %q, want %d like %q", problems, len(tc.problems), tc.problems)
			}
			for i, p := range tc.problems {
				if !strings.Contains(problems[i], p) {
					t.Errorf("problem %d = %q, want it to contain %q", i, problems[i], p)
				}
			}
		})
	}
}

func sp(s string) *string { return &s }
func ip(i int) *int       { return &i }

// Spec §13.1 mapping of scenarios and clients, without a database.
func TestConvert(t *testing.T) {
	l := Legacy{
		Services: []Service{{Path: "svc", Name: "Svc", UpstreamURL: "http://u.test"}},
		Scenarios: []Scenario{
			{ID: 7, Name: "s", Service: "svc", RequestMethod: sp(" post "), RequestPath: sp("//x/"),
				RequestCondition: sp(""), ResponseCode: ip(0), ResponseBody: sp(""),
				ResponseHeaders: json.RawMessage(`{"Connection": "close", "X-Ok": "1", "Bad Name": "x", "X-Break": "a\nb"}`)},
		},
		Clients: []Client{
			{ID: 3, Name: " c ", Enabled: true, Condition: json.RawMessage(`{"ip": "10.0.0.1"}`), Token: sp("tmck_abc")},
		},
		Assignments: []Assignment{{ClientID: 3, ScenarioID: 7}, {ClientID: 3, ScenarioID: 99}},
	}
	d, issues := Convert(l)

	if len(d.Scenarios) != 1 {
		t.Fatalf("scenarios %+v", d.Scenarios)
	}
	f := d.Scenarios[0].Fields
	if *f.RequestMethod != "POST" || *f.RequestPath != "x" || f.RequestCondition != nil || f.ResponseCode != nil || f.ResponseBody != nil {
		t.Errorf("scenario fields %+v", f)
	}
	if len(f.ResponseHeaders) != 1 || *f.ResponseHeaders["X-Ok"] != "1" {
		t.Errorf("headers %v", f.ResponseHeaders)
	}
	if len(d.Clients) != 1 || d.Clients[0].Fields.Name != "c" || !d.Clients[0].Fields.Enabled || len(d.Clients[0].TokenHash) != 32 {
		t.Errorf("clients %+v", d.Clients)
	}
	if !slices.Equal(d.Assignments, []store.ImportAssignment{{ClientID: 3, ScenarioID: 7}}) {
		t.Errorf("assignments %+v", d.Assignments)
	}

	var reasons []string
	for _, is := range issues {
		reasons = append(reasons, is.Entity+" "+is.LegacyID+": "+is.Reason)
	}
	want := []string{
		`scenario 7: response header dropped: "Bad Name" is not a valid header name`,
		`scenario 7: response header dropped: "Connection" is set by tmock and cannot be part of a scenario`,
		`scenario 7: response header dropped: the value of "X-Break" must not contain line breaks`,
		`assignment 3/99: not imported: scenario 99 of client 3 is not imported`,
	}
	if !slices.Equal(reasons, want) {
		t.Errorf("issues:\n%s\nwant:\n%s", strings.Join(reasons, "\n"), strings.Join(want, "\n"))
	}
}

func TestTruthy(t *testing.T) {
	for _, v := range []any{true, "x", 1.0, map[string]any{}, []any{}} {
		if !truthy(v) {
			t.Errorf("truthy(%#v) = false", v)
		}
	}
	for _, v := range []any{nil, false, "", 0.0} {
		if truthy(v) {
			t.Errorf("truthy(%#v) = true", v)
		}
	}
}

// Spec §2.4.3: issue reasons are logged, so they never quote header values, bodies,
// request conditions, regex patterns or tokens. Each field below holds a secret in a
// form the import reports on.
func TestIssuesHoldNoSecrets(t *testing.T) {
	const secret = "S3CRET-Bearer-abc"
	l := Legacy{
		Services: []Service{{Path: "svc", Name: "Svc", UpstreamURL: "http://u.test"}},
		Scenarios: []Scenario{
			{ID: 1, Name: "cond", Service: "svc", RequestCondition: sp(`$request.headers.authorization == "` + secret + `" &&`)},
			{ID: 2, Name: "tpl", Service: "svc", ResponseBody: sp(`<% TEMPLATE: LiquidJS %>{{ "` + secret + `" | }}`)},
			{ID: 3, Name: "hdr", Service: "svc", ResponseHeaders: json.RawMessage(`{"Authorization": {"v": "` + secret + `"}, "X-B": "a\n` + secret + `"}`)},
		},
		Clients: []Client{
			{ID: 1, Name: "a", Condition: json.RawMessage(`{"headerRegex": {"header": "Authorization", "value": "(?<=` + secret + `)"}}`), Token: sp("tmck_" + secret)},
			{ID: 2, Name: "b", Condition: json.RawMessage(`{"headerMatch": {"header": "Authorization", "value": "` + secret + strings.Repeat("x", 300) + `"}}`), Token: sp("tmck_" + secret)},
		},
	}
	_, issues := Convert(l)
	if len(issues) < 6 {
		t.Fatalf("only %d issues: %v", len(issues), issues)
	}
	for _, is := range issues {
		if strings.Contains(is.Reason, secret) || strings.Contains(is.LegacyID, secret) {
			t.Errorf("issue quotes a secret: %s %s: %s", is.Entity, is.LegacyID, is.Reason)
		}
	}
}

// Renamed duplicates stay within the length limit and never collide, so the
// transaction cannot fail on them.
func TestUniqueNames(t *testing.T) {
	long := strings.Repeat("n", 250)
	l := Legacy{
		Services: []Service{{Path: "svc", Name: "Svc", UpstreamURL: "http://u.test"}},
		Scenarios: []Scenario{
			{ID: 1, Name: long, Service: "svc"}, {ID: 2, Name: long, Service: "svc"},
			{ID: 3, Name: "x", Service: "svc"}, {ID: 4, Name: "x (legacy 5)", Service: "svc"}, {ID: 5, Name: "x", Service: "svc"},
			// a duplicate that is left out anyway is not renamed
			{ID: 6, Name: "y", Service: "svc"}, {ID: 7, Name: "y", Service: "svc", RequestMethod: sp("FETCH")},
		},
		Clients: []Client{{ID: 1, Name: "Legacy client 2"}, {ID: 2, Name: ""}},
	}
	d, issues := Convert(l)
	seen := map[string]bool{}
	for _, s := range d.Scenarios {
		if n := len([]rune(s.Fields.Name)); n > maxName || seen[s.Fields.Name] {
			t.Errorf("scenario %d: name %q (%d characters, seen %v)", s.LegacyID, s.Fields.Name, n, seen[s.Fields.Name])
		}
		seen[s.Fields.Name] = true
	}
	if !seen["x (legacy 5, 2)"] || !seen[strings.Repeat("n", maxName-len(" (legacy 2)"))+" (legacy 2)"] {
		t.Errorf("names %v", seen)
	}
	if d.Clients[1].Fields.Name != "Legacy client 2 (legacy 2)" {
		t.Errorf("client names %q, %q", d.Clients[0].Fields.Name, d.Clients[1].Fields.Name)
	}
	for _, is := range issues {
		if is.LegacyID == "7" && strings.Contains(is.Reason, "imported as") {
			t.Errorf("scenario 7 is left out but reported as renamed: %s", is.Reason)
		}
	}
}

// When " a" and "a" both exist, "a" keeps its path and its scenarios.
func TestCleanPathWins(t *testing.T) {
	l := Legacy{
		Services:  []Service{{Path: " shop", Name: "Spaced", UpstreamURL: "http://u.test"}, {Path: "shop", Name: "Shop", UpstreamURL: "http://u.test"}},
		Scenarios: []Scenario{{ID: 1, Name: "s", Service: "shop"}},
	}
	d, _ := Convert(l)
	if len(d.Services) != 1 || d.Services[0].Name != "Shop" || len(d.Scenarios) != 1 {
		t.Errorf("services %+v, scenarios %+v", d.Services, d.Scenarios)
	}
}

// Numbers in legacy header values keep their digits.
func TestHeaderNumbers(t *testing.T) {
	c := converter{}
	h := c.headers("1", json.RawMessage(`{"X-Id": 12345678901234567890, "X-F": 1.50}`))
	if *h["X-Id"] != "12345678901234567890" || *h["X-F"] != "1.50" {
		t.Errorf("headers %q %q", *h["X-Id"], *h["X-F"])
	}
	if h := c.headers("1", json.RawMessage(`null`)); h != nil || len(c.issues) != 2 {
		t.Errorf("null headers: %v, issues %v", h, c.issues)
	}
}
