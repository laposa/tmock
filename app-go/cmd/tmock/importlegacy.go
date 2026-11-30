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
		// Not quoted: it may be a DSN with a password, given without --legacy-dsn.
		return o, errors.New("unexpected argument; the DSN goes after --legacy-dsn")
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
	legacy, err := db.OpenFrom(ctx, o.legacyDSN, "--legacy-dsn (or "+legacyDSNEnv+")")
	if err != nil {
		return fmt.Errorf("legacy database: %w", err)
	}
	defer legacy.Close()

	res, err := legacyimport.Run(ctx, legacy, store.NewImporter(pool), o.dryRun, logger)
	if err != nil && res.Read == (legacyimport.Counts{}) {
		return err // reading the legacy database failed: there is nothing to report
	}
	// Also when the write failed: the issues may explain why.
	werr := legacyimport.WriteReport(out, res)
	if err != nil {
		return fmt.Errorf("nothing imported: %w", err) // the write is one transaction
	}
	return werr
}
