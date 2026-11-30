package legacyimport

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/laposa/tmock/app-go/internal/logx"
	"github.com/laposa/tmock/app-go/internal/store"
)

// Result is what an import read, what it imported (or, in a dry run or when the write
// failed, would have imported) and what it reported.
type Result struct {
	DryRun bool
	// Written is true when the import was written.
	Written bool
	// TargetEmpty is false when the target already has services, scenarios or clients.
	// A real run then refuses (store.ErrNotEmpty); a dry run only says so.
	TargetEmpty bool
	Read        Counts
	Imported    Counts
	Issues      []Issue
}

// Counts counts services, scenarios, clients and assignments.
type Counts struct {
	Services, Scenarios, Clients, Assignments int
}

// Run reads the legacy database, converts it and, unless dryRun, writes it to the target
// in one transaction (spec §13.1). It logs tmock.import.issue for every issue and
// tmock.import.finished at the end. When the target is not empty, a real run returns
// store.ErrNotEmpty and writes nothing.
func Run(ctx context.Context, legacy *sql.DB, target *store.Importer, dryRun bool, logger *slog.Logger) (Result, error) {
	l, err := Read(ctx, legacy)
	if err != nil {
		return Result{}, err
	}
	data, issues := Convert(l)
	res := Result{
		DryRun:   dryRun,
		Read:     Counts{len(l.Services), len(l.Scenarios), len(l.Clients), len(l.Assignments)},
		Imported: Counts{len(data.Services), len(data.Scenarios), len(data.Clients), len(data.Assignments)},
		Issues:   issues,
	}

	// The issues are logged before the write, so that they are there when it fails too.
	for _, is := range issues {
		logger.LogAttrs(ctx, slog.LevelWarn, fmt.Sprintf("legacy import: %s %s: %s", is.Entity, is.LegacyID, is.Reason),
			slog.String(logx.AttrEventName, logx.EventImportIssue),
			slog.String(logx.AttrEntityType, is.Entity),
			slog.String(logx.AttrLegacyID, is.LegacyID),
			slog.String(logx.AttrImportReason, is.Reason))
	}
	if dryRun {
		if res.TargetEmpty, err = target.Empty(ctx); err != nil {
			return res, err
		}
	} else {
		err := target.Import(ctx, data)
		res.TargetEmpty = !errors.Is(err, store.ErrNotEmpty)
		if err != nil {
			return res, err
		}
		res.Written = true
	}

	msg := "legacy import finished"
	if dryRun {
		msg = "legacy import dry run finished; nothing was written"
	}
	logger.LogAttrs(ctx, slog.LevelInfo, msg,
		slog.String(logx.AttrEventName, logx.EventImportFinished),
		slog.Bool(logx.AttrImportDryRun, dryRun),
		slog.Int(logx.AttrImportServices, res.Imported.Services),
		slog.Int(logx.AttrImportScenarios, res.Imported.Scenarios),
		slog.Int(logx.AttrImportClients, res.Imported.Clients),
		slog.Int(logx.AttrImportIssues, len(issues)))
	return res, nil
}

// WriteReport writes r for a person to read.
func WriteReport(w io.Writer, r Result) error {
	var b strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&b, format, args...) }
	verb := "Imported"
	switch {
	case r.DryRun:
		verb = "Would import (dry run, nothing written)"
	case !r.Written:
		verb = "Would have imported (nothing written)"
	}
	p("Legacy import\n")
	p("  Read: %s\n", r.Read)
	p("  %s: %s\n", verb, r.Imported)
	if !r.TargetEmpty {
		if r.DryRun {
			p("  The target database already has services, scenarios or clients: a real run would refuse.\n")
		} else {
			p("  The target database already has services, scenarios or clients, so nothing was imported.\n")
		}
	}
	if len(r.Issues) == 0 {
		p("\nNo issues.\n")
	} else {
		p("\nIssues (%d):\n", len(r.Issues))
		for _, is := range r.Issues {
			p("  %s %s: %s\n", is.Entity, is.LegacyID, is.Reason)
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func (c Counts) String() string {
	return fmt.Sprintf("%d services, %d scenarios, %d clients, %d assignments", c.Services, c.Scenarios, c.Clients, c.Assignments)
}
