// Package legacyimport imports services, scenarios and clients from the legacy Node app's
// database (spec §13.1): Read takes them from the mp_* tables, Convert maps them to what
// tmock stores and reports what it had to change, and Run does both and writes the result
// through store.Importer.
package legacyimport

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
)

// Legacy is the content of the legacy tables, as stored.
type Legacy struct {
	Services    []Service
	Scenarios   []Scenario
	Clients     []Client
	Assignments []Assignment
}

// Service is a row of mp_services.
type Service struct {
	Path, Name, UpstreamURL string
}

// Scenario is a row of mp_scenarios.
type Scenario struct {
	ID               int64
	Name             string
	Service          string
	RequestMethod    *string
	RequestPath      *string
	RequestCondition *string
	ResponseCode     *int
	ResponseHeaders  json.RawMessage // jsonb; nil when NULL
	ResponseBody     *string
	SkipProxy        bool
}

// Client is a row of mp_clients. The token is stored in plain text.
type Client struct {
	ID        int64
	Name      string
	Enabled   bool
	Condition json.RawMessage // jsonb; nil when NULL
	Token     *string
}

// Assignment is a row of mp_clients_scenarios.
type Assignment struct {
	ClientID, ScenarioID int64
}

// Read reads the legacy tables in one read-only transaction, so the four of them are one
// consistent snapshot even while the legacy app is running. It changes nothing. Rows come
// in a stable order: services by path, the rest by id.
func Read(ctx context.Context, legacy *sql.DB) (Legacy, error) {
	tx, err := legacy.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return Legacy{}, fmt.Errorf("legacy database: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var l Legacy
	err = query(ctx, tx, `SELECT path, name, upstream_url FROM mp_services ORDER BY path`, func(rows *sql.Rows) error {
		var s Service
		err := rows.Scan(&s.Path, &s.Name, &s.UpstreamURL)
		l.Services = append(l.Services, s)
		return err
	})
	if err != nil {
		return Legacy{}, err
	}
	err = query(ctx, tx, `SELECT id, name, service, request_method, request_path, request_condition,
		response_code, response_headers, response_body, skip_proxy FROM mp_scenarios ORDER BY id`, func(rows *sql.Rows) error {
		var s Scenario
		var headers []byte
		err := rows.Scan(&s.ID, &s.Name, &s.Service, &s.RequestMethod, &s.RequestPath, &s.RequestCondition,
			&s.ResponseCode, &headers, &s.ResponseBody, &s.SkipProxy)
		s.ResponseHeaders = headers
		l.Scenarios = append(l.Scenarios, s)
		return err
	})
	if err != nil {
		return Legacy{}, err
	}
	err = query(ctx, tx, `SELECT id, name, enabled, condition, token FROM mp_clients ORDER BY id`, func(rows *sql.Rows) error {
		var c Client
		var cond []byte
		err := rows.Scan(&c.ID, &c.Name, &c.Enabled, &cond, &c.Token)
		c.Condition = cond
		l.Clients = append(l.Clients, c)
		return err
	})
	if err != nil {
		return Legacy{}, err
	}
	err = query(ctx, tx, `SELECT client_id, scenario_id FROM mp_clients_scenarios ORDER BY client_id, scenario_id`, func(rows *sql.Rows) error {
		var a Assignment
		err := rows.Scan(&a.ClientID, &a.ScenarioID)
		l.Assignments = append(l.Assignments, a)
		return err
	})
	if err != nil {
		return Legacy{}, err
	}
	return l, nil
}

func query(ctx context.Context, tx *sql.Tx, q string, row func(*sql.Rows) error) error {
	rows, err := tx.QueryContext(ctx, q)
	if err != nil {
		return fmt.Errorf("legacy database: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		if err := row(rows); err != nil {
			return fmt.Errorf("legacy database: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("legacy database: %w", err)
	}
	return nil
}
