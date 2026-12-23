//go:build !no_pg

// adr: 20261024224230
package apidserver_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

// A clone of an account already at its database limit stops at once, records
// managed_postgres_quota_exceeded and its status names the limit
// (ADR-20261024224230 amendment 2026-12-16). Prod 2026-12-16: windmill's
// clone at 10 of 10 databases reported only target_database_failed.
func TestPGDatabaseCloneAtQuotaNamesTheLimit(t *testing.T) {
	d := newDatabaseCloneFixture(t)
	ctx := t.Context()
	service := *d.f.Postgres()
	for _, name := range []string{"extra-1", "extra-2"} {
		if _, err := service.Create(ctx, managedpostgres.CreateRequest{AccountID: d.acct.ID, Name: name, Spec: managedpostgres.Spec{Region: "eu", PostgresMajor: 17,
			Class: managedpostgres.ClassDevelopment, Availability: managedpostgres.AvailabilitySingleZone, ScaleToZero: true, StorageLimitBytes: 1 << 30, RestoreWindowSeconds: 3600}}); err != nil {
			t.Fatal(name, err)
		}
	}

	op := d.admitted("stage", "at-quota")
	current := d.step(op.OperationID)
	for range 6 {
		if current.ErrorCode != "" || current.Status == state.CloneOperationCompensated {
			break
		}
		current = d.step(op.OperationID)
	}
	if current.ErrorCode != state.CloneFailureDatabaseQuota {
		t.Fatalf("clone at the database limit = %s/%s, want %s", current.Status, current.ErrorCode, state.CloneFailureDatabaseQuota)
	}

	req, rec := apidserver.ProjectRequest(http.MethodGet, "/v1/projects/"+d.project.Slug+"/environment-clones/"+op.OperationID, d.project.Slug, nil)
	req.SetPathValue("clone", op.OperationID)
	(*d.f.Srv()).GetProjectEnvironmentCloneOperation(rec, req, d.acct)
	var status api.ProjectEnvironmentCloneOperationResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("status = %d %s, %v", rec.Code, rec.Body.String(), err)
	}
	if status.ErrorCode != state.CloneFailureDatabaseQuota || status.ErrorDetail == nil || status.ErrorDetail.Limit != 3 || status.ErrorDetail.Observed != 3 ||
		status.ErrorDetail.DocsURL == "" || status.ErrorDetail.Message == "" {
		t.Fatalf("status does not name the limit: %s", rec.Body.String())
	}
}
