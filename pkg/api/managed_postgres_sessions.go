package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/dbguest"
)

type ManagedPostgresSessions struct {
	DatabaseID string `json:"database_id"`
	dbguest.Sessions
	Lookup *ManagedPostgresSessionLookup `json:"lookup,omitempty"`
}

const (
	PostgresSessionFound       = "found"
	PostgresSessionGone        = "gone"
	PostgresSessionPIDReused   = "pid_reused"
	PostgresSessionParked      = "parked"
	PostgresSessionUnavailable = "unavailable"
)

type ManagedPostgresSessionLookup struct {
	PID       int32               `json:"pid"`
	Status    string              `json:"status"`
	SampledAt *time.Time          `json:"sampled_at,omitempty"`
	Session   *dbguest.SessionRow `json:"session,omitempty"`
}

type CancelManagedPostgresQueryRequest struct {
	TargetID string `json:"target_id"`
}

type ManagedPostgresQueryCancellation struct {
	DatabaseID string `json:"database_id"`
	TargetID   string `json:"target_id"`
	Outcome    string `json:"outcome"`
}

func (c *Client) ListManagedPostgresSessions(ctx context.Context, id string) (ManagedPostgresSessions, error) {
	return c.listManagedPostgresSessions(ctx, "/v1/postgres", id)
}

func (c *Client) ListOrgManagedPostgresSessions(ctx context.Context, org, id string) (ManagedPostgresSessions, error) {
	return c.listManagedPostgresSessions(ctx, orgPostgresPath(org), id)
}

func (c *Client) listManagedPostgresSessions(ctx context.Context, prefix, id string) (ManagedPostgresSessions, error) {
	var report ManagedPostgresSessions
	err := c.do(ctx, http.MethodGet, prefix+"/databases/"+url.PathEscape(id)+"/sessions", nil, &report)
	return report, err
}

func (c *Client) LookupManagedPostgresSession(ctx context.Context, org, id string, pid int32, backendStart *time.Time) (ManagedPostgresSessions, error) {
	prefix := "/v1/postgres"
	if org != "" {
		prefix = orgPostgresPath(org)
	}
	params := url.Values{"pid": {strconv.FormatInt(int64(pid), 10)}}
	if backendStart != nil {
		params.Set("backend_start", backendStart.UTC().Format(time.RFC3339Nano))
	}
	var report ManagedPostgresSessions
	err := c.do(ctx, http.MethodGet, prefix+"/databases/"+url.PathEscape(id)+"/sessions?"+params.Encode(), nil, &report)
	if err != nil {
		return ManagedPostgresSessions{}, err
	}
	// An older API may ignore the PID and return its general session list.
	lookup := report.Lookup
	if report.DatabaseID != id || lookup == nil || lookup.PID != pid ||
		(lookup.Status == PostgresSessionFound && (lookup.Session == nil || lookup.Session.PID != pid ||
			(backendStart != nil && (lookup.Session.BackendStart == nil || !lookup.Session.BackendStart.Equal(*backendStart))))) {
		return ManagedPostgresSessions{DatabaseID: id, Sessions: dbguest.Sessions{State: dbguest.DiagnosticsUnavailable},
			Lookup: &ManagedPostgresSessionLookup{PID: pid, Status: PostgresSessionUnavailable}}, nil
	}
	report.Sample = nil
	if lookup.Status != PostgresSessionFound {
		lookup.Session = nil
	} else {
		lookup.Session.TargetID = ""
	}
	return report, nil
}

func (c *Client) CancelManagedPostgresQuery(ctx context.Context, id string, req CancelManagedPostgresQueryRequest) (ManagedPostgresQueryCancellation, error) {
	return c.cancelManagedPostgresQuery(ctx, "/v1/postgres", id, req)
}

func (c *Client) CancelOrgManagedPostgresQuery(ctx context.Context, org, id string, req CancelManagedPostgresQueryRequest) (ManagedPostgresQueryCancellation, error) {
	return c.cancelManagedPostgresQuery(ctx, orgPostgresPath(org), id, req)
}

func (c *Client) cancelManagedPostgresQuery(ctx context.Context, prefix, id string, req CancelManagedPostgresQueryRequest) (ManagedPostgresQueryCancellation, error) {
	var report ManagedPostgresQueryCancellation
	err := c.do(ctx, http.MethodPost, prefix+"/databases/"+url.PathEscape(id)+"/cancel-query", req, &report)
	return report, err
}
