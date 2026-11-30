package logx

import "testing"

func TestRedactURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://123:glc_token@otlp.example.com/v1/logs": "https://123:xxxxx@otlp.example.com/v1/logs",
		"http://user@host/x":                             "http://user@host/x",
		"http://host:4318":                               "http://host:4318",
		"http://a b:c@%zz":                               "(not a valid URL)",
	} {
		if got := RedactURL(raw); got != want {
			t.Errorf("RedactURL(%q) = %q, want %q", raw, got, want)
		}
	}
}
