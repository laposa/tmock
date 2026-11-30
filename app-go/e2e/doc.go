// Package e2e is the end-to-end smoke test of the tmock binary (spec §11.1): it builds
// cmd/tmock, runs migrate, seed and serve against a fresh schema of the test database,
// and drives the dashboard and the proxy over HTTP, with a fake upstream and a fake
// OpenTelemetry collector. It runs when TMOCK_TEST_DATABASE_URL is set (make test-db).
package e2e
