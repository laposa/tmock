package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/laposa/tmock/app-go/internal/db"
)

// ErrNotEmpty is returned by Importer.Import when the target already has services,
// scenarios or clients (spec §13.1).
var ErrNotEmpty = errors.New("the database already has services, scenarios or clients; the legacy import only runs on an empty one")

// ImportData is everything the legacy import writes, already validated (spec §13.1).
// Scenarios, clients and assignments refer to each other by their legacy ids.
type ImportData struct {
	Services    []ServiceFields
	Scenarios   []ImportScenario
	Clients     []ImportClient
	Assignments []ImportAssignment
}

// ImportScenario is a scenario of ImportData. Fields.ServiceID is ignored: the scenario
// belongs to the imported service with path Service.
type ImportScenario struct {
	LegacyID int64
	Service  string
	Fields   ScenarioFields
}

// ImportClient is a client of ImportData, with the SHA-256 of its token or nil.
type ImportClient struct {
	LegacyID  int64
	Fields    ClientFields
	TokenHash []byte
}

// ImportAssignment assigns a scenario to a client, both by legacy id.
type ImportAssignment struct {
	ClientID, ScenarioID int64
}

// Importer writes the legacy import.
type Importer struct{ db *sql.DB }

// NewImporter returns the importer on pool.
func NewImporter(pool *sql.DB) *Importer { return &Importer{db: pool} }

// Empty reports whether there are no services, scenarios and clients.
func (r *Importer) Empty(ctx context.Context) (bool, error) {
	return empty(ctx, r.db)
}

func empty(ctx context.Context, q querier) (bool, error) {
	var found bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM services) OR EXISTS (SELECT 1 FROM scenarios)
		OR EXISTS (SELECT 1 FROM clients)`).Scan(&found)
	return !found, db.MapError(err)
}

// Import writes d in one transaction. The tables are locked against writes first, so a
// server running at the same time cannot add rows in between; if they are not empty,
// it returns ErrNotEmpty and writes nothing. Any other failure rolls everything back.
func (r *Importer) Import(ctx context.Context, d ImportData) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return db.MapError(err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `LOCK TABLE services, scenarios, clients, client_scenarios IN EXCLUSIVE MODE`); err != nil {
		return db.MapError(err)
	}
	ok, err := empty(ctx, tx)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotEmpty
	}

	services := map[string]int64{}
	for _, s := range d.Services {
		var id int64
		err := tx.QueryRowContext(ctx, `INSERT INTO services (path, name, upstream_url) VALUES ($1, $2, $3) RETURNING id`,
			s.Path, s.Name, s.UpstreamURL).Scan(&id)
		if err != nil {
			return fmt.Errorf("importing service %q: %w", s.Path, db.MapError(err))
		}
		services[s.Path] = id
	}

	scenarios := map[int64]int64{}
	for _, s := range d.Scenarios {
		serviceID, ok := services[s.Service]
		if !ok {
			return fmt.Errorf("importing scenario %d: service %q is not imported", s.LegacyID, s.Service)
		}
		headers, err := headersValue(s.Fields.ResponseHeaders)
		if err != nil {
			return err
		}
		f := s.Fields
		var id int64
		err = tx.QueryRowContext(ctx, `INSERT INTO scenarios (service_id, name, request_method, request_path,
			request_condition, response_code, response_headers, response_body, skip_proxy)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id`,
			serviceID, f.Name, f.RequestMethod, f.RequestPath, f.RequestCondition,
			f.ResponseCode, headers, f.ResponseBody, f.SkipProxy).Scan(&id)
		if err != nil {
			return fmt.Errorf("importing scenario %d: %w", s.LegacyID, db.MapError(err))
		}
		scenarios[s.LegacyID] = id
	}

	clients := map[int64]int64{}
	for _, c := range d.Clients {
		var id int64
		err := tx.QueryRowContext(ctx, `INSERT INTO clients (name, enabled, condition, token_hash) VALUES ($1, $2, $3, $4) RETURNING id`,
			c.Fields.Name, c.Fields.Enabled, jsonValue(c.Fields.Condition), bytesValue(c.TokenHash)).Scan(&id)
		if err != nil {
			return fmt.Errorf("importing client %d: %w", c.LegacyID, db.MapError(err))
		}
		clients[c.LegacyID] = id
	}

	for _, a := range d.Assignments {
		cid, ok1 := clients[a.ClientID]
		sid, ok2 := scenarios[a.ScenarioID]
		if !ok1 || !ok2 {
			return fmt.Errorf("importing the assignment of scenario %d to client %d: one of them is not imported", a.ScenarioID, a.ClientID)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO client_scenarios (client_id, scenario_id) VALUES ($1, $2)`, cid, sid); err != nil {
			return fmt.Errorf("importing the assignment of scenario %d to client %d: %w", a.ScenarioID, a.ClientID, db.MapError(err))
		}
	}
	return db.MapError(tx.Commit())
}

// bytesValue is a nullable bytea parameter: NULL for nil.
func bytesValue(b []byte) any {
	if b == nil {
		return nil
	}
	return b
}
