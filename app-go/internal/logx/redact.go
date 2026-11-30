package logx

import "net/url"

// RedactURL is raw with any password masked ("https://user:xxxxx@host/…"), safe to log
// (spec §2.4.3): upstream and collector URLs may carry credentials (review after I17). A
// value that does not parse as a URL is not shown at all, since it cannot be masked
// reliably.
func RedactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "(not a valid URL)"
	}
	return u.Redacted()
}
