package legacyimport

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"regexp/syntax"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/laposa/tmock/app-go/internal/condition"
)

// legacyOrder is the order in which the legacy app looked at a node's predicates: it used
// the first one present and ignored the rest (api/src/common/utils/helpers.ts).
var legacyOrder = []string{"and", "or", "ip", "cidr", "headerMatch", "headerRegex"}

// convertCondition turns a legacy client condition (jsonb) into a valid tmock condition
// (spec §13.1) and lists what it changed. The legacy app took a predicate as present when
// its value was truthy in JavaScript, so "" and null are absent, and it trimmed ip.
//
//   - A node with several predicates becomes an "and" of them, with the node's "not";
//     the legacy app used only the first, so this is reported.
//   - A node with no predicate is dropped (the legacy app let it match every request).
//   - A predicate tmock rejects (a regex that is not RE2, an invalid IP or CIDR, a header
//     name or value that is not 1–255 characters, a value of the wrong type) is dropped,
//     and so is an "and" or "or" left without conditions by that.
//   - Unknown fields are ignored.
//
// A nil result is no condition.
func convertCondition(raw json.RawMessage) (*condition.Condition, []string) {
	if raw == nil {
		return nil, nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, []string{"is not valid JSON; imported without a condition"}
	}
	if v == nil {
		return nil, nil
	}
	var problems []string
	c := convertNode(v, "", &problems)
	return c, problems
}

func convertNode(v any, path string, problems *[]string) *condition.Condition {
	at := path
	if at == "" {
		at = "the root node"
	}
	add := func(format string, args ...any) { *problems = append(*problems, fmt.Sprintf(format, args...)) }

	node, ok := v.(map[string]any)
	if !ok {
		add("%s is not an object; dropped", at)
		return nil
	}
	var unknown []string
	for k := range node {
		if k != "not" && !slices.Contains(legacyOrder, k) {
			unknown = append(unknown, k)
		}
	}
	sort.Strings(unknown)
	for _, k := range unknown {
		add("%s: unknown field %q ignored", at, k)
	}

	var present, kept []string
	var preds []condition.Condition
	for _, key := range legacyOrder {
		val, ok := node[key]
		if !ok || !truthy(val) {
			continue
		}
		present = append(present, key)
		if p := convertPredicate(key, val, join(path, key), problems); p != nil {
			preds = append(preds, *p)
			kept = append(kept, key)
		}
	}
	not := truthy(node["not"])

	switch {
	case len(present) == 0:
		add("%s has no predicate; dropped (the legacy app let it match every request)", at)
		return nil
	case len(preds) == 0:
		if len(present) > 1 { // with one, its own problem already says it was dropped
			add("%s has no valid predicate left; dropped", at)
		}
		return nil
	case len(preds) > 1:
		add("%s has %d predicates (%s); the legacy app used only %s, tmock requires all of them (and)",
			at, len(present), strings.Join(present, ", "), present[0])
	case len(present) > 1 && kept[0] != present[0]:
		add("%s has %d predicates (%s); the legacy app used only %s, which is dropped, so %s is used instead",
			at, len(present), strings.Join(present, ", "), present[0], kept[0])
	case len(present) > 1:
		add("%s has %d predicates (%s); the legacy app used only %s, and so does tmock (the others are dropped)",
			at, len(present), strings.Join(present, ", "), present[0])
	}
	if len(preds) == 1 {
		preds[0].Not = not
		return &preds[0]
	}
	return &condition.Condition{And: preds, Not: not}
}

// convertPredicate converts one predicate of a node, or returns nil (and a problem) when
// tmock cannot take it.
func convertPredicate(key string, val any, path string, problems *[]string) *condition.Condition {
	add := func(format string, args ...any) { *problems = append(*problems, fmt.Sprintf(format, args...)) }
	var c condition.Condition
	switch key {
	case "and", "or":
		items, ok := val.([]any)
		if !ok {
			add("%s is not a list; dropped", path)
			return nil
		}
		children := []condition.Condition{} // an empty list stays a (empty) list
		for i, item := range items {
			if ch := convertNode(item, path+"["+strconv.Itoa(i)+"]", problems); ch != nil {
				children = append(children, *ch)
			}
		}
		if len(items) > 0 && len(children) == 0 {
			add("%s has no condition left; dropped", path)
			return nil
		}
		if key == "and" {
			c.And = children
		} else {
			c.Or = children
		}
	case "ip", "cidr":
		s, ok := val.(string)
		if !ok {
			add("%s is not a string; dropped", path)
			return nil
		}
		s = strings.TrimSpace(s)
		if key == "ip" {
			c.IP = &s
		} else {
			c.CIDR = &s
		}
	case "headerMatch", "headerRegex":
		h, ok := header(val)
		if !ok {
			add("%s is not an object with a string header and value; dropped", path)
			return nil
		}
		if key == "headerMatch" {
			c.HeaderMatch = &h
		} else {
			c.HeaderRegex = &h
		}
	}
	if c.HeaderRegex != nil {
		// Checked here first: Go's message quotes the pattern, which may be a secret (a
		// token in Authorization), and the report is logged (spec §2.4.3).
		if _, err := regexp.Compile(c.HeaderRegex.Value); err != nil {
			code := "invalid"
			var se *syntax.Error
			if errors.As(err, &se) {
				code = string(se.Code)
			}
			add("%s.value is not a valid RE2 regular expression (%s); dropped", path, code)
			return nil
		}
	}
	// The leaves are checked by the same rules as the API; and/or children already were.
	if c.And == nil && c.Or == nil {
		if p := condition.Validate(&c); len(p) > 0 {
			add("%s %s; dropped", join(path, strings.TrimPrefix(p[0].Path, key)), p[0].Message)
			return nil
		}
	}
	return &c
}

func header(v any) (condition.Header, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return condition.Header{}, false
	}
	name, ok1 := m["header"].(string)
	value, ok2 := m["value"].(string)
	return condition.Header{Header: name, Value: value}, ok1 && ok2
}

// truthy is JavaScript's truthiness for a decoded JSON value.
func truthy(v any) bool {
	switch v := v.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case float64:
		return v != 0
	}
	return true // objects and arrays, even empty ones
}

func join(path, field string) string {
	field = strings.TrimPrefix(field, ".")
	switch {
	case field == "":
		return path
	case path == "":
		return field
	}
	return path + "." + field
}
