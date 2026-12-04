# Tmock (Go)

The Go rewrite of Tmock: REST API, proxy/mock engine and server-rendered dashboard in one
module and one binary. The legacy Node app lives in `../api` and `../app` until cutover.

- **Why and what:** [../intent.md](../intent.md) and [../spec.md](../spec.md).
- **Status:** iteration **I17** (packaging, e2e smoke test and cutover guide; milestone M3). You can log in and manage services, scenarios,
  clients (with the condition builder, scenario assignments and client tokens), and, as an
  admin, user accounts; every user can edit their own account. The REST API has login,
  logout, `me` and CRUD on `/api/service`, `/api/scenario`, `/api/client` (with client tokens)
  and `/api/user` (with `/api/user/profile`). `/api/proxy/{service}/…` matches clients by
  their conditions, picks a scenario (including its request condition) and mocks the
  response (or forwards the request unchanged); a body that starts with
  `<% TEMPLATE: LiquidJS %>` is a Liquid template, rendered on every request. The REST API
  is documented in `openapi/openapi.json`, browsable at `/swagger`. `tmock import-legacy`
  copies services, scenarios and clients from the legacy app's database. Progress is
  tracked in spec §16.

## Prerequisites

- Go 1.25 or newer (see [Installing Go](#installing-go) below).
- Docker with Compose v2, for PostgreSQL and the optional OpenTelemetry Collector.
- `psql` (optional), to look at the database from the host.

## Installing Go

Use the official release from <https://go.dev/dl/>. Distribution packages (`apt install golang`
and similar) are often older than the 1.25 this module needs.

### Linux and WSL

Pick the latest stable version from <https://go.dev/dl/> (use `linux-arm64` on ARM machines):

```bash
GO_VERSION=1.27.4   # replace with the current release
curl -fLO "https://go.dev/dl/go${GO_VERSION}.linux-amd64.tar.gz"
sudo rm -rf /usr/local/go                      # remove any previous install first
sudo tar -C /usr/local -xzf "go${GO_VERSION}.linux-amd64.tar.gz"
rm "go${GO_VERSION}.linux-amd64.tar.gz"
```

Then put Go on your `PATH`. Add this line to `~/.profile` (or `~/.bashrc` / `~/.zshrc`) and
open a new terminal:

```bash
export PATH="$PATH:/usr/local/go/bin:$HOME/go/bin"
```

`/usr/local/go/bin` holds `go` and `gofmt`; `$HOME/go/bin` is where `go install` puts tools.

### macOS

Either run the `.pkg` installer from <https://go.dev/dl/>, which installs to `/usr/local/go`
and adds it to your `PATH`, or use Homebrew: `brew install go`.

### Windows

Develop inside WSL and follow the Linux steps. Native Windows works with the `.msi` installer
from <https://go.dev/dl/>, but the Makefile expects a Unix shell.

### Check the install

```bash
go version   # go version go1.27.4 linux/amd64 (or newer)
go env GOPATH GOROOT
```

**Upgrading** is the same as installing: remove `/usr/local/go` and unpack the new release.
If your Go is at least 1.21 but older than the module needs, the `go` command downloads the
required toolchain automatically the first time you build (this is controlled by
`GOTOOLCHAIN`, and `auto` is the default).

**Go installed but not on your `PATH`?** Either add the `export` line above, or pass the
binaries to make: `make GO=/usr/local/go/bin/go GOFMT=/usr/local/go/bin/gofmt <target>`.

## Run and verify

All commands run in `app-go/`. `make help` lists every target.

```bash
cp .env.example .env   # once; it points at the database below and sets ADMIN_*
make db-up     # PostgreSQL 17 on localhost:5432, user/password/database "tmock"
make check     # gofmt check + go vet + go test (DB tests are skipped)
make test-db   # all tests, including the DB integration tests and the e2e smoke test, against make db-up
make run       # migrate, seed and serve on http://localhost:3000 (set PORT to change)
make dev       # the same, with live reload of static/: CSS changes apply in place, JS reloads the page
make otel-up   # optional: OpenTelemetry Collector on localhost:4318 (make otel-logs to watch)
make db-down   # stop the containers; make db-reset also deletes the database volume
```

The commands of the binary. `make build` writes it to `bin/tmock`; it is not installed on
your `PATH`, so run it as `bin/tmock <command>` from `app-go/` (or without building:
`go run ./cmd/tmock <command>`). `make migrate`, `make seed` and `make run` build it first.

| Command | What it does |
|---|---|
| `bin/tmock serve` (default) | Runs the server. Refuses to start while migrations are pending, unless `MIGRATE_ON_START=true`, which applies them first |
| `bin/tmock migrate` | Applies pending migrations from `internal/db/migrations/` and exits. Safe to run concurrently |
| `bin/tmock seed` | Creates the first admin from `ADMIN_NAME`, `ADMIN_EMAIL` and `ADMIN_PASSWORD` if there are no users; otherwise does nothing |
| `bin/tmock import-legacy --legacy-dsn <dsn> [--dry-run]` | Imports services, scenarios and clients from the legacy database (read-only) into this one, which must have none yet, and prints a report. `LEGACY_DATABASE_URL` can hold the DSN instead |

Exporting logs to the local collector:

```bash
make otel-up
OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318 LOG_LEVEL=debug make run
# in another terminal:
curl -H 'traceparent: 00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01' localhost:3000/api/status
make otel-logs
```

Stop the collector (`docker compose --profile otel stop otel-collector`) and requests stay
fast; after about 30 s of retries the console reports `OTLP log export failed`.

Trying the proxy with the fake upstream `cmd/echo-upstream`, which answers every request with
a JSON description of what it received:

```bash
go run ./cmd/echo-upstream          # localhost:8081; -status 503, -delay 2s, -gzip, -addr :9000
make run                            # in another terminal
# in the dashboard (Services → Add Service): path "echo", upstream URL http://localhost:8081/base
curl -i 'localhost:3000/api/proxy/echo/a/b?x=1'   # echo shows "url": "/base/a/b?x=1"
curl -i localhost:3000/api/proxy/nope              # 404 Service not found
```

Mocking a response, with echo-upstream running as above:

1. **Scenarios → Add Scenario**: service "echo", name "boom"; switch on Code (`500`) and Body
   (`{"error":"boom"}`).
2. **Clients → Add Client** "local", then **Conditions** → Add Expression → IP Address
   `127.0.0.1` → Save; switch the client on, and assign "boom" with ⊕.
3. `curl -i localhost:3000/api/proxy/echo/a` answers `500 {"error":"boom"}` with
   `X-Tmock-Status: mocked`, `X-Tmock-Client: local` and `X-Tmock-Scenario: boom`; the
   echo-upstream console shows that the upstream was still called. Switch on **Skip Proxy**
   and the upstream sees nothing. Switch the client off and the request is proxied again.
4. A browser preflight:
   `curl -i -X OPTIONS -H 'Origin: https://app.example' -H 'Access-Control-Request-Method: POST' localhost:3000/api/proxy/echo/a`
   answers `204` with the CORS headers (`PROXY_CORS_ALLOWED_ORIGINS` limits the origins).

A scenario applies when one of the matching clients has it assigned and its Method, Path
(compared case-insensitively, without the query) and Condition fit; the first such scenario
in name order wins.

Request conditions (spec §7.4) are expressions over `$request`: `method`, `path` (the whole
path, `/api/proxy/…` included), `query`, `headers` (lower-case names), `body` (JSON, or the
form fields) and `ip`, with `==`, `!=`, `<`, `<=`, `>`, `>=`, `&&`, `||`, `!` and
parentheses. With the "boom" scenario above:

1. Edit it: switch on **Condition** and enter `$request.body.userId == "42"`; Skip Proxy on.
2. `curl -i localhost:3000/api/proxy/echo/a -H 'Content-Type: application/json' -d '{"userId":"42"}'`
   answers `500 {"error":"boom"}`; with `-d '{"userId":"7"}'` the request is proxied and the
   echo shows the body unchanged.
3. Enter `$request.body.userId = "42"` and Save: the editor shows
   `column 22: "=" is not an operator; use "==" to compare` under the field, and the REST
   API answers `400` with the same message in `details.requestCondition`.
4. A body over 10 MB gets `413` when a condition needs it, and is streamed otherwise.

The parser has a fuzz test: `go test -run '^$' -fuzz FuzzParse -fuzztime 60s ./internal/expr`.

Response templates (spec §8): a body that starts with `<% TEMPLATE: LiquidJS %>` is a
Liquid template (a subset: output with filters, `assign`, `capture`, `if`, `unless`,
`case`, `for`, `raw`, `comment`), rendered with an empty context on every request. With
the "boom" scenario above (Condition off, Skip Proxy on):

1. Set its Body to
   `<% TEMPLATE: LiquidJS %>{% assign seconds = 5 | times: 24 | times: 60 | times: 60 %}{"validFrom": "{{ 'now' | date: "%s" | plus: seconds | date: "%Y-%m-%d" }}"}`
   and Save. `curl -i localhost:3000/api/proxy/echo/a` answers `{"validFrom": "<today + 5 days>"}`.
   Change `5` to `10` and Save: the next request shows today + 10 days.
2. Dates are shown in the process's time zone: `TZ=Europe/Dublin make run`, and
   `{{ 'now' | date: "%H:%M %Z" }}` shows Dublin time (`GMT` or `IST`).
3. Break the syntax (`{{ 1 | }}`) and Save: the editor shows
   `line 1, column 32: expected a filter name after "|", but found nothing` under the body,
   and the REST API answers `400` with it in `details.responseBody`. Positions count the
   marker.
4. A template that fails while rendering (`{{ 1 | divided_by: 0 }}`) is sent as stored,
   marker included, and logs `tmock.template.render_failed` at `warn`.

The cases with their expected output are in `internal/liquid/testdata/cases.txt`; the
template parser has a fuzz test too: `go test -run '^$' -fuzz FuzzParse -fuzztime 60s ./internal/liquid`.

Each proxy request is logged once, as `tmock.proxy.request` (`<ip> <METHOD> <url> <status>
[client …; scenario …; mocked: …] <ms>ms <size>`); a failing upstream answers `502 Bad Gateway` and logs
`tmock.proxy.upstream_failed`. The proxy reads a cached catalog of services, scenarios and
clients (`CACHE_TTL`, default `10m`; `DISABLE_CACHE=true` reads the database on every
request). Every change made in the dashboard or the REST API invalidates it, so the next proxy
request sees the change; at `LOG_LEVEL=debug` each rebuild logs `tmock.catalog.rebuilt`. With
several replicas, each has its own cache: changes reach the others within `CACHE_TTL`.

Proxy limits (spec §7.7): `PROXY_UPSTREAM_TIMEOUT` (default `30s`) bounds connecting to the
upstream, the TLS handshake and the wait for its response headers, but not a streamed body.
Request headers over 1 MB get `431`; upstream response headers over 1 MB give a `502`
(`error.type=response_headers_too_large`). A request body is only limited (10 MB, `413`) when
a request condition has to read it; otherwise bodies are streamed in both directions without a
limit. A scenario cannot set `Content-Length`, `Transfer-Encoding` or a hop-by-hop header
(`Connection`, `Keep-Alive`, `Proxy-Connection`, `TE`, `Trailer`, `Upgrade`): tmock frames the
response itself. Saving one is a `400`, and the catalog drops any that an older scenario
still has, with a warning.

The dashboard's session cookie (`tmock_session`) never reaches an upstream, and no
upstream or scenario can set it. Other cookies pass both ways. Open security proposals,
which are not built yet, are in spec §9.7.

**M2 check** (milestone M2, spec §12): with `go run ./cmd/echo-upstream` and `make run`
running, `TMOCK_EMAIL=… TMOCK_PASSWORD=… dev/m2-check.sh` creates a service `m2` with
scenarios and clients, goes through every proxy row of §12 (request conditions, templates,
cache, scenario order, path matching, `x-tmock-*` headers, forwarded headers, RE2 and IPv6
conditions, CORS), printing what to expect next to each result, and deletes what it
created. The settings that need a restart are listed at the end. The same combinations are
tested automatically in `internal/proxy/e2e_test.go`, over real HTTP and concurrently (run it
with `-race`).

**Proxy benchmark** (the no-scenario path, with an in-memory upstream):
`go test ./internal/proxy -run '^$' -bench Passthrough -benchmem`. On a Ryzen 7 9800X3D
(I13): about 5 µs, 4.2 KB and 55 allocations per request, or 66 allocations with three
clients checked. Before I13, a 32 KB copy buffer per response made it 37 KB per request.
These are now pooled. The rest is `ReverseProxy` cloning the request, routing and the log line.

**Working on styles** (`make dev`). The binary embeds `static/`, so with `make run` a
change to `app.css` or `app.js` needs a rebuild. `make dev` serves `static/` from disk
instead (`DEV_STATIC_DIR=static`) and adds a small script to every page that listens to
`/dev/reload`: save `app.css` and the open page restyles in place, keeping open dialogs,
form input and scroll position; save `app.js` (or another file in `static/`) and it
reloads. Changes to Go code (pages, components) still need a restart; the page reloads by
itself once the server is back. The live-reload script (`static/dev-reload.js`) is not
embedded, so production binaries have neither it nor the endpoint.

**UI checks** (I16). Every page and dialog works with the keyboard alone: Tab and
Shift+Tab move through it, Enter and Space press buttons and switches, Escape closes a
popover, an "Add Expression" menu or a dialog (asking first when there are unsaved
changes). After a switch, a chip's ✕ or a condition-builder edit, the focus stays where
the work is. The confirmation dialog focuses Cancel. Toasts stay while hovered or
focused. A thin bar at the top and a spinner in the button show a request in flight.
With the browser's developer tools open, no page or dialog should log an error or a CSP
violation; in light and dark mode the colours meet WCAG AA contrast (4.5:1).

**API docs** (I14): with `make run`, open http://localhost:3000/swagger. It lists every REST
endpoint from `openapi/openapi.json` (also served at `/swagger/openapi.json`). To use "Try it
out", run `POST /api/auth/login` on the page (or log in to the dashboard in the same
browser): the browser then sends the session cookie with each request. The page loads
Swagger UI from jsDelivr, pinned to one version with SRI hashes (`openapi/openapi.go`), so it
needs internet access; its CSP allows only those two files and its own inline script.

The document is written by hand. When you add, remove or change an API route, update
`openapi/openapi.json` in the same change: `go test ./openapi` fails while a registered route
is missing from it, or it documents one that does not exist.

**Legacy import** (I15, spec §13.1). Try it against a copy of the legacy database, never
the production one directly (the import only reads from it, but a copy costs nothing):

```bash
# load a pg_dump of the legacy database into a database of its own, e.g. in the dev container:
docker exec tmock-go-postgres-1 psql -U tmock -d postgres -c 'CREATE DATABASE legacy_copy'
docker exec -i tmock-go-postgres-1 psql -U tmock -d legacy_copy < tmock_dump.sql
export LEGACY_DATABASE_URL='postgres://tmock:tmock@localhost:5432/legacy_copy?sslmode=disable'
bin/tmock import-legacy --dry-run   # the report; writes nothing
bin/tmock import-legacy             # imports into DATABASE_URL, in one transaction
```

The target needs the current schema (`bin/tmock migrate`) and must have no services,
scenarios or clients; users do not count, so `bin/tmock seed` can run first. A second run
refuses. The report lists everything that was not taken over as it was (each one is also
logged as `tmock.import.issue`): for example a request condition that does not parse is
dropped, and a client whose condition had to change is imported disabled. Legacy client
tokens keep working. The dumps contain password hashes and tokens: keep them out of git
(`/tmock_dump_*.sql` is ignored at the repository root).

**Production image** (spec §13.2). `app-go/Dockerfile` builds on Docker Hardened Images: the
Go toolchain image `dhi.io/golang:*-dev` for the build, `dhi.io/static` (no shell, no package
manager, CA certificates and tzdata, user 65532) for the runtime, both pinned by digest. The
registry needs a (free) Docker Hub account:

```bash
docker login dhi.io
make docker                                   # from app-go/; same as: docker build -f app-go/Dockerfile -t tmock-go . (from the root)
docker run --rm tmock-go help
docker run --rm --network host --read-only --cap-drop ALL --security-opt no-new-privileges \
  -e DATABASE_URL='postgres://tmock:tmock@localhost:5432/tmock?sslmode=disable' tmock-go migrate
docker run --rm --network host --read-only --cap-drop ALL --security-opt no-new-privileges \
  -e DATABASE_URL='postgres://tmock:tmock@localhost:5432/tmock?sslmode=disable' tmock-go   # serve on :3000
```

The image is about 25 MB and works with a read-only root filesystem and no capabilities;
run it that way in production. The build context is the repository root, but
`Dockerfile.dockerignore` (an allowlist) sends only `go.mod`, `go.sum`, `cmd/`, `internal/`,
`openapi/` and `static/`, without tests: database dumps, `.env` files and `node_modules`
never reach the build. When a package outside those directories becomes part of the
binary, add it there. To update a base image, change its tag and digest together (the
commands are in the Dockerfile).

Without `SESSION_SECRET`, sessions end when the server restarts (spec §9.2); set one in `.env` to
keep them.

Ports already taken? `TMOCK_DB_PORT=5433 make db-up`, `TMOCK_OTEL_PORT=14318 make otel-up`
(and `TMOCK_DB_PORT=5433 make test-db`; point `DATABASE_URL` in `.env` at the same port).

## Database

PostgreSQL 17, through pgx's `database/sql` driver (spec §3.3). `internal/db` opens
the pool and checks the connection at start-up, maps unique and foreign-key violations to
`db.ErrUnique` and `db.ErrForeignKey` (re-exported by `internal/store`), and runs the
migrations.

- **Migrations** are `internal/db/migrations/NNNN_name.sql`, embedded in the binary, applied in
  order, each in a transaction, under an advisory lock, and recorded in `schema_migrations`.
  They are forward-only: never edit a released file; add a new one.
- **DB tests** run only when `TMOCK_TEST_DATABASE_URL` is set (`make test-db` sets it).
  `internal/db/dbtest` gives each test its own schema (`t_<random>` via `search_path`),
  dropped afterwards, so tests run in parallel against one database. At most 4 DB tests per
  package hold a schema at once, which keeps a full run under PostgreSQL's 100 connections.
- **Passwords** are hashed with PBKDF2-HMAC-SHA-256, 600,000 iterations (`internal/password`,
  spec §9.1).

## Configuration

All settings come from environment variables; a `.env` file in the working directory fills
in anything not set in the environment. Start from the example:

```bash
cp .env.example .env
```

Invalid values stop start-up with a list of every problem found. Booleans accept only
`true`, `false`, `1` and `0`; empty values count as unset. Durations are Go durations
(`30s`, `10m`). The reference below follows spec §4.2, which explains the less obvious ones.

**Server and sessions**

| Variable | Default | Meaning |
|---|---|---|
| `PORT` | `3000` | Listen port |
| `TMOCK_ENV` | `development` | `production`: secure cookies, HSTS, `upgrade-insecure-requests`, and `SESSION_SECRET` is required |
| `SESSION_SECRET` | random per process | At least 32 characters (`openssl rand -base64 48`). Without it, sessions end when the server restarts |
| `TZ` | system | Time zone of the `date` filter in templates |
| `MIGRATE_ON_START` | `false` | Apply pending migrations before serving; otherwise `serve` refuses to start while any are pending |
| `DEV_STATIC_DIR` | — | Development only (refused in production): serve `/static/` from this directory (`static`), uncached, with live reload. `make dev` sets it |

**Database**

| Variable | Default | Meaning |
|---|---|---|
| `DATABASE_URL` | — | Full PostgreSQL DSN. When unset, it is built from the `DATABASE_*` variables below |
| `DATABASE_HOST`, `DATABASE_PORT`, `DATABASE_NAME`, `DATABASE_USER`, `DATABASE_PASSWORD` | —, `5432`, —, —, — | The connection, when there is no `DATABASE_URL`. Host, name and user go together |
| `DATABASE_ENABLE_SSL` | `false` | `true`: `sslmode=require` |
| `LEGACY_DATABASE_URL` | — | `import-legacy` only: the legacy database, instead of `--legacy-dsn` |

**Proxy**

| Variable | Default | Meaning |
|---|---|---|
| `CACHE_TTL` | `10m` | How long the proxy's catalog of services, scenarios and clients is cached |
| `DISABLE_CACHE` | `false` | `true`: read the database on every proxy request |
| `PROXY_UPSTREAM_TIMEOUT` | `30s` | For connecting, the TLS handshake and the response headers, each; not the body |
| `PROXY_REMOVE_FORWARDED_HEADERS` | `false` | `true`: strip `x-forwarded-host`, `-port`, `-proto`, `-scheme`, `x-scheme` and `x-forwarded-server` upstream |
| `PROXY_CORS_ALLOWED_ORIGINS` | any origin | Comma-separated origins the proxy's CORS answers reflect |
| `SERVICES_UPSTREAM_OVERRIDES` | — | `path::url,path::url`: upstream URLs that replace the stored ones |

An upstream URL may carry credentials (`https://user:pass@api.example.com`): the proxy sends
them as Basic auth unless the client sent an `Authorization` header of its own, and logs
show them masked.

**Logging and OpenTelemetry** (spec §2.4)

| Variable | Default | Meaning |
|---|---|---|
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `LOG_FORMAT` | `text` | `text` or `json`, for the console only |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | — | Base URL of an OTLP/HTTP collector (`http://otel-collector:4318`); setting it turns log export on |
| `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT` | — | The full logs URL, used as is; wins over the base endpoint |
| `OTEL_EXPORTER_OTLP_HEADERS` (`_LOGS_HEADERS`) | — | `key=value,…` sent with every export; never logged |
| `OTEL_EXPORTER_OTLP_PROTOCOL` (`_LOGS_PROTOCOL`) | `http/json` | The only supported value |
| `OTEL_EXPORTER_OTLP_TIMEOUT` (`_LOGS_TIMEOUT`) | `10000` | Per request, in ms |
| `OTEL_EXPORTER_OTLP_COMPRESSION` (`_LOGS_COMPRESSION`) | `none` | `none` or `gzip` |
| `OTEL_SERVICE_NAME`, `OTEL_RESOURCE_ATTRIBUTES` | `tmock`, — | Resource attributes of every record |
| `OTEL_LOGS_EXPORTER`, `OTEL_SDK_DISABLED` | `otlp`, `false` | `none` / `true` turn export off even with an endpoint |
| `OTEL_BLRP_SCHEDULE_DELAY`, `_MAX_QUEUE_SIZE`, `_MAX_EXPORT_BATCH_SIZE`, `_EXPORT_TIMEOUT` | `1000`, `2048`, `512`, `30000` | Batching: delay (ms), queue, batch size, time per batch (ms) |

**First admin** (`tmock seed` only)

| Variable | Default | Meaning |
|---|---|---|
| `ADMIN_NAME`, `ADMIN_EMAIL`, `ADMIN_PASSWORD` | `Admin`, —, — | Created when there are no users; email and password are required then |

## Deployment and migration

For whoever deploys tmock and moves a team over from the legacy app (spec §13). Read
**Configuration** above for every variable.

### The image

`app-go/Dockerfile` builds a ~25 MB image on Docker Hardened Images: a static binary on
`dhi.io/static` (no shell, no package manager; CA certificates and tzdata included),
running as the unprivileged user 65532. Build it from the repository root; pulling the
base images needs a Docker Hub account:

```bash
docker login dhi.io
docker build -f app-go/Dockerfile -t tmock-go .     # or: make docker (in app-go/)
```

CI runs the tests and builds the image on every pull request
(`.github/workflows/test-go.yaml`). On a push to `master` that touches `app-go/`,
`.github/workflows/build-go.yaml` runs the same checks and, if they pass, publishes
`laposa/tmock:latest` and `laposa/tmock:master-<yymmdd>.<sha>` to Docker Hub. The legacy app
is published as `laposa/tmock:legacy` and `laposa/tmock:legacy-<yymmdd>`
(`build-legacy.yaml`).

### Running it

```bash
docker run -d --name tmock -p 3000:3000 \
  --read-only --cap-drop ALL --security-opt no-new-privileges \
  -e TMOCK_ENV=production \
  -e SESSION_SECRET="$(openssl rand -base64 48)" \
  -e DATABASE_URL='postgres://tmock:…@db:5432/tmock?sslmode=require' \
  -e TZ=Europe/Dublin \
  tmock-go
```

- **Production needs** `TMOCK_ENV=production` (secure cookies, HSTS) and a fixed
  `SESSION_SECRET` of at least 32 characters, the same on every replica; without a fixed
  one, sessions end at every restart. Keep the secret in your secret store, not in the
  image.
- **TLS** is terminated in front of tmock (a load balancer or reverse proxy). That proxy must
  **set or overwrite** `X-Real-IP` or `X-Forwarded-For` (or Cloudflare's
  `CF-Connecting-IP`): tmock trusts them as sent, to know which client a request comes
  from (spec §7.3). If a client could send its own, it could pose as another client's IP.
- **Health:** `GET /status` (also `/api/status`) answers `200 {"status":"ok"}`; use it for
  liveness and readiness probes. The image has no shell or HTTP client, so there is no
  Docker `HEALTHCHECK`.
- **Shutdown:** on SIGTERM tmock stops accepting connections and waits up to 20 s for open
  requests, under Kubernetes' default 30 s grace period.
- **The filesystem** can be read-only (`--read-only`): tmock writes nothing to disk.
- **Time zone:** set `TZ` for the `date` filter of templates; the image has the zone data.
- **Who gets an account:** any dashboard user can create services and scenarios, and a
  scenario's response (or an upstream's) is served on the dashboard's own origin. A
  scenario that answers with HTML and a script runs that script as whoever opens its URL,
  with their session. Give dashboard accounts only to people you would trust as admins
  (spec §9.7 P2, declined).
- **Password changes** end the user's other sessions; an admin's reset ends all of them
  (spec §9.7 P3).

### Migrations and the first admin

`serve` refuses to start while migrations are pending. Either run them as a one-off job or
init container before the new version starts:

```bash
docker run --rm -e DATABASE_URL=… tmock-go migrate    # safe to run concurrently
```

or set `MIGRATE_ON_START=true` (simplest with a single replica). The first admin comes
from `tmock seed`, which does nothing once there are users:

```bash
docker run --rm -e DATABASE_URL=… -e ADMIN_EMAIL=you@example.com -e ADMIN_PASSWORD=… tmock-go seed
```

### More than one replica

Each replica keeps its own cache of services, scenarios and clients for the proxy. A change
made through one replica is seen by the others within `CACHE_TTL` (default `10m`), so with
more than one replica set a short TTL, for example `CACHE_TTL=5s` (spec §7.2). Sessions are
in the database, so any replica can serve any user, as long as they share
`SESSION_SECRET`.

### Sending logs to an OpenTelemetry collector

tmock logs to the console and, when `OTEL_EXPORTER_OTLP_ENDPOINT` is set, also exports
every log record, with its named event and the request's trace id (`traceparent`), over
OTLP/HTTP with JSON (spec §2.4):

```bash
-e OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector:4318 \
-e OTEL_SERVICE_NAME=tmock \
-e OTEL_RESOURCE_ATTRIBUTES=deployment.environment=production
```

A minimal collector that receives them and forwards them on (replace the exporter with
your backend's; `dev/otelcol.yaml` is the local variant that prints them):

```yaml
receivers:
  otlp:
    protocols:
      http:
        endpoint: 0.0.0.0:4318
processors:
  batch: {}
exporters:
  otlphttp:
    endpoint: https://logs.example.com   # your log backend
service:
  pipelines:
    logs:
      receivers: [otlp]
      processors: [batch]
      exporters: [otlphttp]
```

Only `http/json` is supported. Export never slows requests down: records are batched, and
when the collector is down they are retried for a while and then dropped, with a warning
on the console.

### Moving over from the legacy app

1. **Prepare.** Create a new, empty database for tmock. Deploy the image, run `migrate`,
   then `seed` for the first admin.
2. **Rehearse the import** against the production legacy database, which it only reads:
   ```bash
   docker run --rm -e DATABASE_URL=… -e LEGACY_DATABASE_URL='postgres://…/legacy' tmock-go import-legacy --dry-run
   ```
   Review the report: every line is something that was not taken over as it was (a request
   condition that does not parse, a client imported disabled because its condition had to
   change, …). Fix what matters in the legacy app and rehearse again.
3. **Import** for real, without `--dry-run`. It runs in one transaction and refuses a
   database that already has services, scenarios or clients, so a failed run can simply be
   repeated. Client tokens keep working.
4. **Accounts.** Users are not imported: admins recreate them under Accounts.
5. **Switch over.** Point the services under test and the test automation at tmock. Proxy
   URLs stay the same apart from the host (`/api/proxy/<service>/…`). Automation that calls
   the REST API needs the changes below; the API is documented at `/swagger`.
6. **Retire** the legacy deployment and database once everyone has signed off. Then, in a
   separate pull request, delete `api/`, `app/`, the root `Dockerfile` and `build.yaml`,
   and move this documentation into the root `README.md`.

### What users and automation owners will notice

| Area | Legacy app | tmock |
|---|---|---|
| Accounts | Existing users and passwords | Not imported; admins recreate them |
| Client tokens | Stored in plain text; "View" shows them any time | Stored hashed; shown once when generated. Imported tokens keep working |
| REST responses | `{"message": …}` envelopes; `201` on login; `404` for duplicates | The resource itself; `409` for duplicates; `204` on delete. Errors are `{"status", "message", "details"}` |
| REST auth | Session plus a CSRF token from `/api/auth/csrf-token` | Session only, no CSRF token; or `X-Client-Token` for a client |
| Removed endpoints | `PUT` upserts, `GET /api/client/active`, the two `clear-cache` endpoints, `/api/auth/csrf-token` | Use `GET` then `POST`/`PATCH`; the cache is cleared automatically |
| Renamed endpoint | `POST /api/client/deactivate/all` | `POST /api/client/disable-all` |
| Request conditions | JavaScript | A small, safe expression language; ones that do not parse are reported by the import |
| Client conditions | IPv4-only CIDR; JavaScript regex | IPv4 and IPv6; RE2 regex syntax |
| Templates | Output cached for up to 10 minutes by accident | Rendered on every request |
| Cache | Not refreshed after a service change | Refreshed after every change |
| Scenario order | Undefined | By name: the first match wins |
| Path matching | The whole rest of the URL, query string included | The path only, without the query string or leading/trailing `/`, case-insensitive |
| `x-tmock-*` headers | Missing on skip-proxy responses | Always present |
| Scenario headers | Any header | `Content-Length`, `Transfer-Encoding`, `Trailer` and hop-by-hop headers are refused |
| `PROXY_REMOVE_FORWARDED_HEADERS` | Any value, even `false`, turned it on | `true`/`false` as written |
| Configuration | `NODE_ENV` | `TMOCK_ENV` |
| `SERVICES_API_KEY` | Sent as `Apikey` to every upstream | Removed; tmock warns at start-up if it is still set. Upstreams that need a key get it from the client's own `Apikey` header, or from credentials in the service's upstream URL (Basic auth) |
| Password change | Other sessions stay valid | Changing your own password logs out your other sessions; an admin's reset logs the user out everywhere |
| Body editor | Syntax highlighting | Plain text area with "Format JSON" |
| Proxy CORS | On every route | Proxy only, with an optional allow-list |
| Logs | Plain console lines | Console lines plus named, structured events; optional export to OpenTelemetry |

## Writing handlers

REST handlers are thin: decode, call a use case in `internal/app`, write the result (spec §2.1).

```go
func (a *API) updateService(w http.ResponseWriter, r *http.Request) {
	var p app.ServicePatch // PATCH fields are httpx.Optional[T]: absent, null or a value
	if err := httpx.DecodeJSON(w, r, &p); err != nil { // 400 / 413, §6.2 shape
		httpx.WriteErr(w, r, a.logger, err)
		return
	}
	s, err := a.app.UpdateService(r.Context(), actor(r), r.PathValue("path"), p)
	if err != nil {
		httpx.WriteErr(w, r, a.logger, err) // *app.Error → its status; anything else → logged 500
		return
	}
	httpx.WriteJSON(w, http.StatusOK, s)
}
```

- Use cases return `*app.Error` for expected failures (`app.Invalid`, `NotFound`, `Conflict`, …)
  and translate store errors with `app.StoreError`. Validation collects every problem with
  `httpx.Validator` and field paths built by `httpx.Field("condition", "or", 0, "cidr")`.
- Numeric ids in paths are parsed with `httpx.PathID` (`400` for anything else).
- `internal/server` adds the security headers and cross-origin protection to everything except
  `/api/proxy/*`, and answers unknown API routes with JSON `404`/`405`.
- Routes that need a login are wrapped in `sessions.RequireUser` or `sessions.RequireAdmin`
  (`internal/auth`); the handler reads the user with `auth.UserFrom(r.Context())`.
- Use cases that change something take an `app.Actor` (the logged-in user) and log
  `tmock.entity.changed` themselves (spec §2.4.2).

## Writing UI pages

Every UI element is a component in `internal/views/components`, one file each, with its own
section in `static/app.css` (spec §10.6, §10.7). Pages and layouts only compose components:

```go
components.Form(components.FormProps{
	Action: "/services",
	Attrs:  []g.Node{hx.Post("/services"), hx.Swap("outerHTML")}, // behaviour, never classes
	Fields: []g.Node{components.TextField(components.TextFieldProps{Label: "Name", Name: "name", Error: errs["name"]})},
	Actions: []g.Node{components.Button(components.ButtonProps{Label: "Save", Variant: components.ButtonPrimary, Submit: true})},
})
```

- Only `internal/views/components` sets `class` attributes; a test fails otherwise. A new
  element means a new component, its render test and its `app.css` section.
- Components that hold others (`Form`, `AppHeader`, `PageHeader`, `ConfirmDialog`) decide the
  order of their parts, so a layout change is one edit in one place.
- `internal/views/hx` builds the `hx-*` attributes; nothing that needs eval (`hx-on`, `js:`,
  trigger filters) is allowed.
- Handlers in `internal/web` answer with `redirect` (303, or `HX-Redirect` for htmx), re-render
  a form with `422` on validation errors, and use `fail` for other errors: the status, an error
  toast and `HX-Reswap: none` (spec §10.2).
- `static/app.js` holds the Alpine components (`toasts`, `modal`, `confirm`, `requiredFields`,
  `popover`, `headerRows`, `codeEditor`, `scenarioEditor`, `copyField`, `passwordConfirm`);
  HTML refers to them by name only.
- A list that other actions change can reload itself: the clients table has
  `hx-trigger="clients:changed from:body"`, and a handler raises the event with
  `trigger(w, pages.ClientsChangedEvent, …)` (the assignment and token modals do).
  Another component can ask a question in the confirmation dialog with a `confirm:ask` event
  on `document` (detail `{question, accept}`). A toast is raised from Go with `toast(w, type, title, msg)`,
  the modal closed with `closeModal(w)`; both add to the same `HX-Trigger` header.
- **Modals** (the Services page is the example): a button with `hx-get` and
  `hx-target="#modal-body"` loads a `components.ModalContent` holding a `Form` whose `Footer`
  is a `ModalFooter`. The form posts with `hx-target="#modal-body"`, so a `422` replaces the
  modal content with the re-rendered form. A successful save answers with the refreshed list
  and `HX-Retarget` / `HX-Reswap: outerHTML` pointing at it, plus a toast and `closeModal`.
- **Server-side editing** (the condition builder is the example): every button is a submit
  button with `name`, `value` and a `formaction`, plus `hx-post` to the same URL, so htmx posts
  the whole form with the clicked button's value, and a browser without JavaScript does the
  same. The handler parses the form, applies the edit and renders the form again; only Save
  stores anything. A hidden first submit button makes Enter in a text field mean Save.
- **Optional fields** (the scenario editor is the example): `components.ToggleField` pairs a
  switch with its control and shows one or the other with CSS (`:has`), so it works without
  JavaScript; the handler ignores a control whose switch is off.
- An error about one field (`app.Error.Field`, such as a taken name) is shown next to that
  field; other conflicts above the form.

## Logging

Logs go to stdout as text (`LOG_FORMAT=json` for JSON) at `LOG_LEVEL` (default `info`).
Notable things are logged as **events** with a stable `event.name` attribute, such as
`tmock.http.request` or `tmock.server.started` (spec §2.4.2); build dashboards on those, not on
the message text. Health checks are logged at `debug`. An incoming W3C `traceparent` is
attached to every record of that request (`trace_id`/`span_id` on the console).

Setting `OTEL_EXPORTER_OTLP_ENDPOINT` also exports every record as an OpenTelemetry log
record over OTLP/HTTP (JSON), using the standard `OTEL_*` variables. Logging never blocks a
request: if the collector is slow or down, records queue up and are then dropped, and the
exporter reports that on the console. On shutdown, open requests get 20 s to finish and the
remaining logs 5 s to be sent.

## Layout

See spec §2.3 for the full layout. What exists so far:

```
Dockerfile            production image on Docker Hardened Images (spec §13.2); its build
                      context allowlist is Dockerfile.dockerignore
cmd/tmock/            the binary: config, logging set-up, lifecycle; the only package that
                      wires the UI into the server
cmd/echo-upstream/    dev tool: a fake upstream that echoes each request as JSON
dev/vendorjs/         `make vendor-js`: re-downloads and verifies vendored JavaScript
dev/otelcol.yaml      collector config for `make otel-up`
dev/m2-check.sh       the M2 check: every proxy row of spec §12 against a running tmock
e2e/                  end-to-end smoke test: builds the binary and runs migrate, seed and serve
                      against the test DB, with a fake upstream and OTLP collector (make test-db)
internal/api/         REST handlers (health check, login, logout, me, services, scenarios,
                      clients and the token-or-user guard)
internal/app/         use cases shared by the REST API and the UI; app.Error (spec §2.1, §6.2)
internal/auth/        sessions: cookie, lookup, logout, hourly sweep; the user and admin guards
internal/auth/authtest/  in-memory session store for handler tests
internal/catalog/     the proxy's cached snapshot: TTL, single rebuild, invalidation (spec §7.2)
internal/clientip/    the client-IP rule (spec §7.3)
internal/config/      configuration and .env loading (spec §4)
internal/db/          connection pool, typed errors, migration runner and migrations (spec §3.3, §5)
internal/db/dbtest/   per-test schemas for DB integration tests
internal/expr/        request-condition expressions: parser with error positions, evaluation (spec §7.4)
internal/legacyimport/  `import-legacy`: reads the legacy mp_* tables, maps them (spec §13.1), report
internal/liquid/      the Liquid template subset of response bodies: parser, bounded renderer,
                      filters, strftime dates (spec §8)
internal/password/    PBKDF2 password hashing (spec §9.1)
internal/proxy/       /api/proxy/: service lookup, scenario selection, mocking, upstream forwarding,
                      proxy log (spec §7)
internal/store/       repositories over database/sql (users, sessions, services, scenarios,
                      clients, the catalog snapshot read, and the legacy import's write)
internal/condition/   client conditions: JSON model, parsing, validation, the empty rule
internal/condition/builder/  the condition builder's tree: form ↔ tree ↔ condition, and its edits
internal/httpx/       HTTP plumbing: error format, JSON decode/encode, Optional[T], Validator,
                      panic recovery, security headers, cross-origin protection, proxy CORS
internal/logx/        log handlers, event names, trace context, request log (spec §2.4)
internal/logx/logxtest/  records log events in tests
internal/logx/otlp/   OTLP/HTTP JSON log exporter
internal/server/      assembles the http.Handler (backend; receives the UI from cmd/tmock)
internal/web/         UI routes, page guards, login/logout, redirects, toasts, error mapping,
                      and the static file server
internal/views/components/  every UI element, one file each; the only package that sets classes
internal/views/layout/      page shells: the logged-in page and the bare login page
internal/views/pages/       pages composed from components
internal/views/hx/          htmx attribute helpers
internal/archtest/    import-boundary test (spec §1.3)
openapi/              openapi.json (embedded), the /swagger page and the route-coverage test (spec §6.5)
static/               CSS, JS, images and vendored libraries, embedded with go:embed
```

### Import boundary

Third-party code may only be imported where spec §1.3 allows it: gomponents in
`internal/web` and `internal/views/...`, and pgx in `internal/db`. Backend
packages must not depend on the UI at all, even indirectly; only `cmd/tmock` joins the two.
`internal/archtest` enforces this as part of `make test`, so a stray import fails the build.

## Vendored JavaScript

htmx 4, its `hx-alpine-compat` extension and the Alpine CSP build are committed under
`static/vendor/` and embedded in the binary. `static/vendor/VERSIONS` pins each file's version,
source URL and SHA-256; the `static` package test checks the committed files against it.

- **Verify / restore:** `make vendor-js` downloads every file and fails without writing
  anything unless all checksums match.
- **Upgrade:**
  1. In `VERSIONS`, change the file name, version and URL, and set the checksum to `-`.
  2. Run `make vendor-js`. It downloads the file and writes its checksum into `VERSIONS`.
     Compare that checksum with the publisher's (for example jsdelivr's file hashes).
  3. Update the path constants in `static/static.go`, delete the old file, run `make check`
     and click through the UI.

htmx is configured with `<meta name="htmx-config">` in `internal/views/layout`, not in
`app.js`: htmx 4 reads its configuration while its own script loads.
