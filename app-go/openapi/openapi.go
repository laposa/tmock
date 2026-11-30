// Package openapi serves the hand-written OpenAPI document of the REST API and the
// Swagger UI page that renders it (spec §6.5).
//
// Swagger UI is not vendored: the page loads swagger-ui-dist from a CDN, pinned to one
// version and checked with Subresource Integrity, under a CSP that allows only those files
// and the page's own inline script (spec §9.4).
package openapi

import (
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"

	"github.com/laposa/tmock/app-go/internal/httpx"
)

// Spec is openapi.json, the OpenAPI 3.1 document of spec §6.4. Every route that
// api.RegisterHealth and (*api.API).Register add must be in it, and nothing else; the
// package test checks both directions.
//
//go:embed openapi.json
var Spec []byte

// The Swagger UI release the page loads, and the SRI hashes of its two files. To upgrade,
// change the version and recompute both hashes:
//
//	curl -s <url> | openssl dgst -sha384 -binary | openssl base64 -A
const (
	SwaggerUIVersion = "5.36.0"
	swaggerUIBase    = "https://cdn.jsdelivr.net/npm/swagger-ui-dist@" + SwaggerUIVersion + "/"
	swaggerUIJS      = swaggerUIBase + "swagger-ui-bundle.js"
	swaggerUIJSSRI   = "sha384-fUpRgC19yPykTqzdrUbdAg8NTiu16NEKf9U12J+IJWCg8/1mEI8f2+PEIz60Wyd+"
	swaggerUICSS     = swaggerUIBase + "swagger-ui.css"
	swaggerUICSSSRI  = "sha384-z/AtSaOHGn5MJ5auAHXUypohywlIWLBZo1jeGmhdpVIbCnFhxAH92cwdV41oyINc"
)

// initScript starts Swagger UI. It is inline, allowed by its hash, so that the page needs no
// route besides /swagger and /swagger/openapi.json. "Try it out" requests are same-origin,
// so the browser sends the session cookie with them; no validator badge, which would send
// the document to validator.swagger.io.
const initScript = `window.addEventListener("load", function () {
  window.ui = SwaggerUIBundle({
    url: "/swagger/openapi.json",
    dom_id: "#swagger-ui",
    deepLinking: true,
    validatorUrl: null,
    persistAuthorization: false
  });
});`

var page = []byte(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>tmock API</title>
<link rel="icon" href="/static/favicon.ico">
<link rel="stylesheet" href="` + swaggerUICSS + `" integrity="` + swaggerUICSSSRI + `" crossorigin="anonymous">
</head>
<body>
<div id="swagger-ui"></div>
<script src="` + swaggerUIJS + `" integrity="` + swaggerUIJSSRI + `" crossorigin="anonymous"></script>
<script>` + initScript + `</script>
</body>
</html>
`)

// CSP is the swagger page's Content-Security-Policy: httpx.CSP, with the Swagger UI script
// and the inline script's hash added to script-src, and the stylesheet to style-src.
// Everything else stays as strict (Swagger UI's icons are inline SVG or data: URLs).
var CSP = strings.NewReplacer(
	"script-src 'self';", "script-src 'self' "+swaggerUIJS+" '"+scriptHash(initScript)+"';",
	"style-src 'self'", "style-src 'self' "+swaggerUICSS,
).Replace(httpx.CSP)

func scriptHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
}

// Register adds GET /swagger (the Swagger UI page) and GET /swagger/openapi.json to mux.
// They are meant to sit behind httpx.SecurityHeaders, whose CSP the page replaces with CSP;
// production adds upgrade-insecure-requests to it, as httpx.SecurityHeaders does.
func Register(mux *http.ServeMux, production bool) {
	csp := CSP
	if production {
		csp += "; upgrade-insecure-requests"
	}
	mux.HandleFunc("GET /swagger", func(w http.ResponseWriter, _ *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-cache")
		_, _ = w.Write(page)
	})
	mux.HandleFunc("GET /swagger/openapi.json", func(w http.ResponseWriter, _ *http.Request) {
		h := w.Header()
		h.Set("Content-Type", "application/json")
		h.Set("Content-Length", fmt.Sprint(len(Spec)))
		h.Set("Cache-Control", "no-cache")
		_, _ = w.Write(Spec)
	})
}
