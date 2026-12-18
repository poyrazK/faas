package managedpostgres

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dbguest"
	"github.com/onebox-faas/faas/pkg/dbquerycontrol"
)

type nativeQueryControls interface {
	ListSessions(context.Context, string) (dbguest.Sessions, error)
	CancelQuery(context.Context, string, string) (string, error)
}

func (s *Service) queryControls(ctx context.Context, accountID, id string) (Database, nativeQueryControls, error) {
	d, err := customerDatabase(ctx, s.store, accountID, id)
	if err != nil {
		return d, nil, err
	}
	backend, err := s.registry.Resolve(d.BackendID, d.BackendFingerprint)
	if err != nil {
		return d, nil, err
	}
	native, ok := backend.Provider.(nativeQueryControls)
	if !ok || backend.Driver != "firecracker" {
		return d, nil, ErrUnsupported
	}
	return d, native, nil
}

func (s *Service) ListSessions(ctx context.Context, accountID, id string) (api.ManagedPostgresSessions, error) {
	d, native, err := s.queryControls(ctx, accountID, id)
	if err != nil {
		return api.ManagedPostgresSessions{}, err
	}
	out := api.ManagedPostgresSessions{DatabaseID: d.ID}
	if d.State != StateReady || d.ProviderResourceID == "" {
		out.State = dbguest.DiagnosticsUnavailable
		return out, nil
	}
	out.Sessions, err = native.ListSessions(ctx, d.ProviderResourceID)
	return out, err
}

func (s *Service) LookupSession(ctx context.Context, accountID, id string, pid int32, backendStart *time.Time) (api.ManagedPostgresSessions, error) {
	if pid <= 0 {
		return api.ManagedPostgresSessions{}, ErrInvalid
	}
	d, native, err := s.queryControls(ctx, accountID, id)
	if err != nil && !errors.Is(err, ErrUnsupported) {
		return api.ManagedPostgresSessions{}, err
	}
	sessions := dbguest.Sessions{State: dbguest.DiagnosticsUnavailable}
	if provider, ok := native.(interface {
		LookupSession(context.Context, string, int32) (dbguest.Sessions, error)
	}); ok && d.State == StateReady && d.ProviderResourceID != "" {
		sessions, err = provider.LookupSession(ctx, d.ProviderResourceID, pid)
		if errors.Is(err, ErrUnsupported) {
			sessions = dbguest.Sessions{State: dbguest.DiagnosticsUnavailable}
		} else if err != nil {
			return api.ManagedPostgresSessions{}, err
		}
	}
	return projectSessionLookup(d.ID, pid, backendStart, sessions), nil
}

func projectSessionLookup(id string, pid int32, backendStart *time.Time, sessions dbguest.Sessions) api.ManagedPostgresSessions {
	out := api.ManagedPostgresSessions{DatabaseID: id, Sessions: dbguest.Sessions{State: dbguest.DiagnosticsUnavailable},
		Lookup: &api.ManagedPostgresSessionLookup{PID: pid, Status: api.PostgresSessionUnavailable}}
	if sessions.State == dbguest.DiagnosticsParked {
		out.State, out.Lookup.Status = dbguest.DiagnosticsParked, api.PostgresSessionParked
		return out
	}
	if sessions.State != dbguest.DiagnosticsAvailable || !sessions.Sample.MatchesPID(pid) {
		return out
	}
	out.Lookup.SampledAt = &sessions.Sample.SampledAt
	if len(sessions.Sample.Sessions) == 0 {
		out.State, out.Lookup.Status = dbguest.DiagnosticsAvailable, api.PostgresSessionGone
		return out
	}
	row := sessions.Sample.Sessions[0]
	if backendStart != nil {
		if row.BackendStart == nil || row.BackendStart.IsZero() {
			return out
		}
		if !row.BackendStart.Equal(*backendStart) {
			out.State, out.Lookup.Status = dbguest.DiagnosticsAvailable, api.PostgresSessionPIDReused
			return out
		}
	}
	row.TargetID = ""
	out.State, out.Lookup.Status, out.Lookup.Session = dbguest.DiagnosticsAvailable, api.PostgresSessionFound, &row
	return out
}

func (s *Service) CancelQuery(ctx context.Context, accountID, id, targetID string) (api.ManagedPostgresQueryCancellation, error) {
	d, native, err := s.queryControls(ctx, accountID, id)
	if err != nil {
		return api.ManagedPostgresQueryCancellation{}, err
	}
	if !dbquerycontrol.ValidID(targetID) {
		return api.ManagedPostgresQueryCancellation{}, ErrInvalid
	}
	out := api.ManagedPostgresQueryCancellation{DatabaseID: d.ID, TargetID: targetID}
	if d.State != StateReady || d.ProviderResourceID == "" {
		out.Outcome = dbquerycontrol.Stale
		return out, nil
	}
	out.Outcome, err = native.CancelQuery(ctx, d.ProviderResourceID, targetID)
	return out, err
}
