// Command tmock is the whole Tmock application: REST API, proxy and dashboard (spec §2.2).
//
// It is the composition root: the only package that wires the UI into the server, which
// keeps backend packages free of UI imports (spec §1.3).
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/laposa/tmock/app-go/internal/api"
	"github.com/laposa/tmock/app-go/internal/app"
	"github.com/laposa/tmock/app-go/internal/auth"
	"github.com/laposa/tmock/app-go/internal/catalog"
	"github.com/laposa/tmock/app-go/internal/config"
	"github.com/laposa/tmock/app-go/internal/httpx"
	"github.com/laposa/tmock/app-go/internal/logx"
	"github.com/laposa/tmock/app-go/internal/password"
	"github.com/laposa/tmock/app-go/internal/proxy"
	"github.com/laposa/tmock/app-go/internal/server"
	"github.com/laposa/tmock/app-go/internal/store"
	"github.com/laposa/tmock/app-go/internal/web"
)

const usage = `Usage: tmock [command]

Commands:
  serve    Run the server (default). With MIGRATE_ON_START=true it applies pending
           migrations first; otherwise it refuses to start while any are pending.
  migrate  Apply pending database migrations and exit.
  seed     Create the first admin from ADMIN_NAME, ADMIN_EMAIL and ADMIN_PASSWORD if there
           are no users yet, and exit.
  import-legacy --legacy-dsn postgres://user:pass@host/db [--dry-run]
           Import services, scenarios and clients from the legacy app's database into
           this one, which must have none yet, and print a report. The DSN can come from
           LEGACY_DATABASE_URL instead, which keeps the password out of the shell
           history. --dry-run prints the report without writing anything.
  help     Show this help.

Configuration comes from the environment and an optional .env file in the working
directory; see app-go/README.md.
`

const (
	// drainTimeout is how long a shutdown waits for open requests before closing them.
	// Together with the log flush it stays under Kubernetes' default 30s grace period.
	drainTimeout = 20 * time.Second
	// flushTimeout bounds the final OTLP export (spec §2.4.5).
	flushTimeout = 5 * time.Second
)

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.LookupEnv, os.Stdout, os.Stderr))
}

// run executes a command and returns the process exit code: 0 on success, 1 when the
// command fails, 2 for a usage error.
func run(ctx context.Context, args []string, env config.Lookup, stdout, stderr io.Writer) int {
	cmd := "serve"
	if len(args) > 0 {
		cmd = args[0]
	}
	var imp importOptions
	switch cmd {
	case "serve", "migrate", "seed":
		if len(args) > 1 {
			fmt.Fprintf(stderr, "%s takes no arguments\n\n%s", cmd, usage)
			return 2
		}
	case "import-legacy":
		var err error
		if imp, err = parseImportArgs(args[1:], env); err != nil {
			fmt.Fprintf(stderr, "import-legacy: %v\n\n%s", err, usage)
			return 2
		}
	case "help", "-h", "-help", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "tmock: unknown command %q\n\n%s", cmd, usage)
		return 2
	}

	cfg, err := loadConfig(env)
	if err != nil {
		fmt.Fprintf(stderr, "tmock: %v\n", err)
		return 1
	}
	if cfg.TZ != nil {
		time.Local = cfg.TZ // TZ may come from .env, which the Go runtime does not read
	}

	logs := setupLogging(cfg, stdout)
	slog.SetDefault(logs.logger)
	defer logs.flush()

	// The first SIGINT/SIGTERM starts a graceful shutdown. Once it has, the signals get
	// their default behaviour back, so a second Ctrl-C stops the process at once.
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, stop)

	pool, err := openDatabase(ctx, cfg)
	if err != nil {
		logs.logger.Error(err.Error())
		return 1
	}
	defer pool.Close()

	switch cmd {
	case "migrate":
		err = migrate(ctx, logs.logger, pool)
	case "seed":
		err = seed(ctx, logs.logger, pool, cfg.Admin, password.Default)
	case "import-legacy":
		err = importLegacy(ctx, logs.logger, pool, imp, stdout)
	default:
		err = runServer(ctx, logs.logger, cfg, pool)
	}
	if err != nil {
		logs.logger.Error(err.Error())
		return 1
	}
	return 0
}

// runServer prepares the schema and serves until ctx is cancelled.
func runServer(ctx context.Context, logger *slog.Logger, cfg config.Config, pool *sql.DB) error {
	if cfg.MigrateOnStart {
		if err := migrate(ctx, logger, pool); err != nil {
			return err
		}
	} else if err := requireSchema(ctx, pool); err != nil {
		return err
	}

	ln, err := net.Listen("tcp", net.JoinHostPort("", strconv.Itoa(cfg.Port)))
	if err != nil {
		return fmt.Errorf("cannot listen: %w", err)
	}
	cat := catalog.NewCache(store.NewCatalog(pool), catalog.Options{
		TTL:       cfg.CacheTTL,
		Disabled:  cfg.DisableCache,
		Overrides: cfg.UpstreamOverrides,
		Logger:    logger,
	})
	uc := app.New(pool, app.Options{Logger: logger, Hasher: password.Default, Catalog: cat})
	for _, name := range cfg.Ignored {
		logger.Warn(name + " is set but is no longer supported and has no effect; see spec §9.7 and the README's migration notes")
	}
	if cfg.DevStaticDir != "" {
		logger.Warn(fmt.Sprintf("DEV_STATIC_DIR is set: /static/ is served from %s, uncached, with live reload (development only)", cfg.DevStaticDir))
	}
	sessions := auth.New(store.NewSessions(pool), auth.Options{Secret: cfg.SessionSecret, Secure: cfg.Production(), Logger: logger})
	handler := server.New(server.Options{
		UI: web.Handler(web.Deps{App: uc, Sessions: sessions, Logger: logger,
			DevStaticDir: cfg.DevStaticDir, Stop: ctx.Done()}),
		API: api.New(uc, sessions, logger),
		Proxy: proxy.New(proxy.Options{
			Catalog:                cat,
			Logger:                 logger,
			RemoveForwardedHeaders: cfg.ProxyRemoveForwardedHeaders,
			UpstreamTimeout:        cfg.ProxyUpstreamTimeout,
			CORSAllowedOrigins:     cfg.ProxyCORSAllowedOrigins,
		}),
		Logger:     logger,
		Production: cfg.Production(),
	})

	sweepCtx, stopSweep := context.WithCancel(context.Background())
	swept := make(chan struct{})
	go func() { defer close(swept); sessions.RunSweeper(sweepCtx) }()
	defer func() { stopSweep(); <-swept }()

	if err := serve(ctx, logger, ln, handler, cfg.Env, drainTimeout); err != nil {
		return fmt.Errorf("server failed: %w", err)
	}
	return nil
}

// loadConfig reads the configuration from env, with .env in the working directory as
// fallback (spec §4.1).
func loadConfig(env config.Lookup) (config.Config, error) {
	dotenv := map[string]string{}
	f, err := os.Open(".env")
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return config.Config{}, err
	default:
		defer f.Close()
		if dotenv, err = config.ParseDotenv(f); err != nil {
			return config.Config{}, err
		}
	}
	return config.Load(config.Chain(env, config.MapLookup(dotenv)))
}

// serve runs the HTTP server on ln until ctx is cancelled, then shuts it down: it stops
// accepting connections and waits up to drain for open requests, after which the
// remaining connections are closed.
func serve(ctx context.Context, logger *slog.Logger, ln net.Listener, h http.Handler, env string, drain time.Duration) error {
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    httpx.MaxHeaderBytes, // larger headers get 431
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
		// No WriteTimeout: proxied responses may stream for a long time.
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()

	port := ln.Addr().(*net.TCPAddr).Port
	logger.LogAttrs(ctx, slog.LevelInfo, fmt.Sprintf("tmock listening on port %d", port),
		slog.String(logx.AttrEventName, logx.EventServerStarted),
		slog.Int(logx.AttrServerPort, port),
		slog.String(logx.AttrEnv, env),
	)

	select {
	case err := <-served:
		return err // Serve failed on its own
	case <-ctx.Done():
	}

	logger.Info(fmt.Sprintf("shutting down; waiting up to %s for open requests", drain))
	start := time.Now()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), drain)
	defer cancel()
	forced := false
	if err := srv.Shutdown(shutdownCtx); err != nil {
		forced = true
		_ = srv.Close()
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	msg := "tmock stopped"
	if forced {
		msg = "tmock stopped; open requests were cut off after " + drain.String()
	}
	logger.LogAttrs(context.Background(), slog.LevelInfo, msg,
		slog.String(logx.AttrEventName, logx.EventServerStopped),
		slog.Int64(logx.AttrDurationMS, time.Since(start).Milliseconds()),
		slog.Bool(logx.AttrShutdownForced, forced),
	)
	return nil
}
