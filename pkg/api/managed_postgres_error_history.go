package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

type ManagedPostgresQueryError struct {
	ObservedAt time.Time `json:"observed_at"`
	Severity   string    `json:"severity"`
	SQLState   string    `json:"sqlstate"`
	BindingID  string    `json:"binding_id,omitempty"`
}

type ManagedPostgresErrorHistory struct {
	DatabaseID      string                      `json:"database_id"`
	Enabled         bool                        `json:"enabled"`
	Since           time.Time                   `json:"since"`
	Events          []ManagedPostgresQueryError `json:"events"`
	HasMore         bool                        `json:"has_more"`
	Until           *time.Time                  `json:"until,omitempty"`
	RetentionStatus string                      `json:"retention_status,omitempty"`
}

const PostgresUnattributedBinding = "unattributed"

type ManagedPostgresErrorHistoryWindow struct {
	DatabaseID string    `json:"database_id"`
	From       time.Time `json:"from"`
	Until      time.Time `json:"until"`
	Binding    string    `json:"binding,omitempty"`
}

type SetManagedPostgresErrorHistoryRequest struct {
	Enabled bool `json:"enabled"`
}

func managedPostgresErrorHistoryPath(org, database string) string {
	prefix := "/v1/postgres"
	if org != "" {
		prefix = orgPostgresPath(org)
	}
	return prefix + "/databases/" + url.PathEscape(database) + "/errors"
}

func (c *Client) GetManagedPostgresErrorHistory(ctx context.Context, org, database string, since time.Duration, sqlstate string, limit int) (ManagedPostgresErrorHistory, error) {
	query := url.Values{"since_seconds": {strconv.FormatInt(int64(since/time.Second), 10)}, "limit": {strconv.Itoa(limit)}}
	if sqlstate != "" {
		query.Set("sqlstate", sqlstate)
	}
	var out ManagedPostgresErrorHistory
	err := c.do(ctx, http.MethodGet, managedPostgresErrorHistoryPath(org, database)+"?"+query.Encode(), nil, &out)
	return out, err
}

func (c *Client) GetManagedPostgresErrorHistoryBetween(ctx context.Context, org string, window ManagedPostgresErrorHistoryWindow, sqlstate string, limit int) (ManagedPostgresErrorHistory, error) {
	query := url.Values{
		"from":  {window.From.UTC().Format(time.RFC3339Nano)},
		"until": {window.Until.UTC().Format(time.RFC3339Nano)},
		"limit": {strconv.Itoa(limit)},
	}
	if window.Binding != "" {
		query.Set("binding", window.Binding)
	}
	if sqlstate != "" {
		query.Set("sqlstate", sqlstate)
	}
	var out ManagedPostgresErrorHistory
	err := c.do(ctx, http.MethodGet, managedPostgresErrorHistoryPath(org, window.DatabaseID)+"?"+query.Encode(), nil, &out)
	return out, err
}

func (c *Client) SetManagedPostgresErrorHistory(ctx context.Context, org, database string, request SetManagedPostgresErrorHistoryRequest) (ManagedPostgresErrorHistory, error) {
	var out ManagedPostgresErrorHistory
	err := c.do(ctx, http.MethodPut, managedPostgresErrorHistoryPath(org, database), request, &out)
	return out, err
}
