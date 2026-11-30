package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"

	"github.com/laposa/tmock/app-go/internal/config"
	"github.com/laposa/tmock/app-go/internal/db"
	"github.com/laposa/tmock/app-go/internal/legacyimport"
	"github.com/laposa/tmock/app-go/internal/store"
)

// legacyDSNEnv can hold the legacy database's DSN instead of --legacy-dsn.
const legacyDSNEnv = "LEGACY_DATABASE_URL"

type importOptions struct {
	legacyDSN string
	dryRun    bool
}

// parseImportArgs reads the arguments of import-legacy (spec §13.1).
func parseImportArgs(args []string, env config.Lookup) (importOptions, error) {
	var o importOptions
	fs := flag.NewFlagSet("import-legacy", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // the caller prints the usage
	fs.StringVar(&o.legacyDSN, "legacy-dsn", "", "")
	fs.BoolVar(&o.dryRun, "dry-run", false, "")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if fs.NArg() > 0 {
		return o, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if o.legacyDSN == "" {
		o.legacyDSN, _ = env(legacyDSNEnv)
	}
	if o.legacyDSN == "" {
		return o, fmt.Errorf("--legacy-dsn (or %s) is required", legacyDSNEnv)
	}
	return o, nil
}

// importLegacy runs the legacy import into pool and prints its report to out.
func importLegacy(ctx context.Context, logger *slog.Logger, pool *sql.DB, o importOptions, out io.Writer) error {
	if err := requireSchema(ctx, pool); err != nil {
		return err
	}
	legacy, err := db.Open(ctx, o.legacyDSN)
	if err != nil {
		return fmt.Errorf("legacy database: %w", err)
	}
	defer legacy.Close()

	res, err := legacyimport.Run(ctx, legacy, store.NewImporter(pool), o.dryRun, logger)
	if errors.Is(err, store.ErrNotEmpty) {
		return fmt.Errorf("nothing imported: %w", err)
	}
	if err != nil {
		return err
	}
	return legacyimport.WriteReport(out, res)
}
