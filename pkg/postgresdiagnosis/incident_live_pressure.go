package postgresdiagnosis

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dbguest"
)

type IncidentLivePressure struct {
	IncidentEvidence
	SampledAt    *time.Time                `json:"sampled_at,omitempty"`
	Connections  *IncidentLiveConnections  `json:"connections,omitempty"`
	Transactions *IncidentLiveTransactions `json:"transactions,omitempty"`
	LockDetails  *IncidentLockDetails      `json:"lock_details,omitempty"`
	LockFinding  *IncidentLockFinding      `json:"lock_finding,omitempty"`
}

type IncidentLiveConnections struct {
	Scope string `json:"scope"`
	InUse int64  `json:"in_use"`
	Limit int64  `json:"limit"`
}

type IncidentLiveTransactions struct {
	Scope                   string `json:"scope"`
	LockWaits               int64  `json:"lock_waits"`
	IdleInTransaction       int64  `json:"idle_in_transaction"`
	OldestIdleTransactionMS *int64 `json:"oldest_idle_transaction_ms,omitempty"`
}

// ReadIncidentLivePressure samples the selected running database without waking it.
func ReadIncidentLivePressure(ctx context.Context, client *api.Client, target IncidentTarget, includeLockDetails bool) *IncidentLivePressure {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	view := &IncidentLivePressure{IncidentEvidence: IncidentEvidence{
		Status: "unavailable", Code: "live_pressure_unavailable", Path: incidentDatabasePath(target) + "/diagnostics",
	}}
	var diagnostic api.ManagedPostgresDiagnostics
	var err error
	if target.Organization == "" {
		diagnostic, err = client.GetManagedPostgresDiagnostics(ctx, target.DatabaseID)
	} else {
		diagnostic, err = client.GetOrgManagedPostgresDiagnostics(ctx, target.Organization, target.DatabaseID)
	}
	if err != nil {
		var remote *api.APIError
		if errors.As(err, &remote) {
			switch {
			case remote.Problem.Status == http.StatusUnauthorized || remote.Problem.Status == http.StatusForbidden:
				view.Code = "live_pressure_access_required"
			case remote.Problem.Code == "managed_postgres_unsupported":
				view.Code = "live_pressure_unsupported"
			}
		}
		return view
	}
	if target.DatabaseID == "" || diagnostic.DatabaseID != target.DatabaseID {
		return view
	}
	if diagnostic.State == dbguest.DiagnosticsParked {
		view.Status, view.Code = "parked", "database_parked"
		return view
	}
	sample := diagnostic.Sample
	if diagnostic.State != dbguest.DiagnosticsAvailable || sample == nil || sample.SampledAt.IsZero() ||
		sample.ConnectionLimit <= 0 || sample.Connections < 0 || sample.LockWaits < 0 ||
		sample.IdleInTransaction < 0 || sample.OldestIdleTransactionMS < 0 {
		return view
	}
	view.Status, view.Code = "observed", "live_pressure_observed"
	view.SampledAt = &sample.SampledAt
	view.Connections = &IncidentLiveConnections{Scope: "primary_instance", InUse: sample.Connections, Limit: sample.ConnectionLimit}
	view.Transactions = &IncidentLiveTransactions{
		Scope: "database_wide", LockWaits: sample.LockWaits, IdleInTransaction: sample.IdleInTransaction,
	}
	if sample.IdleInTransaction > 0 {
		view.Transactions.OldestIdleTransactionMS = &sample.OldestIdleTransactionMS
	}
	if includeLockDetails {
		view.LockDetails = projectIncidentLockDetails(sample)
	}
	view.LockFinding = projectIncidentLockFinding(view)
	return view
}
