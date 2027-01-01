//go:build !no_pg

package state_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20270101120000
func TestDeploymentAPIChanges(t *testing.T) {
	pg, ctx, pool := pgWithPool(t)
	for name, s := range map[string]contractTestStore{"mem": state.NewMemStore(), "pg": pg} {
		t.Run(name, func(t *testing.T) {
			account, err := s.CreateAccount(ctx, "api-changes-"+uuid.NewString()+"@example.com", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			app, err := s.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "api-changes-" + uuid.NewString()[:8], Type: state.AppTypeApp,
				RAMMB: 128, MaxConcurrency: 1, IdleTimeoutS: 60, Manifest: state.AppManifest{APIChangeCheck: api.APIChangePolicyBlock}})
			if err != nil {
				t.Fatal(err)
			}
			if got, err := s.AppByID(ctx, app.ID); err != nil || got.Manifest.APIChangeCheck != api.APIChangePolicyBlock {
				t.Fatalf("app setting = %+v, %v", got.Manifest, err)
			}
			var ids []string
			for _, digest := range []string{"sha256:a", "sha256:b", "sha256:c", "sha256:d"} {
				d, err := s.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: digest,
					Status: state.DeployPending, Scope: "default"})
				if err != nil {
					t.Fatal(err)
				}
				ids = append(ids, d.ID)
			}
			if _, err := s.DeploymentAPIChanges(ctx, ids[0]); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("before any check: %v", err)
			}
			const doc = `{"openapi":"3.1.0","paths":{}}`
			breaking := state.APIChangeRecord{BaselineDeploymentID: ids[0], Status: api.APIChangesBreaking, Policy: "block", Accepted: true, DocumentPath: "openapi.json",
				Document: []byte(doc), APIChangeFindings: state.APIChangeFindings{Total: 1, BasePath: "/v1", Literals: map[string][]string{"/{id}": {"/me"}},
					Changes: []api.APIChange{{Kind: "operation_removed", Method: "GET", Path: "/{id}", Summary: "GET /{id} removed"}}}}
			// Two releases with one document share a copy.
			for _, record := range []state.APIChangeRecord{{DeploymentID: ids[0], Status: api.APIChangesFirstRelease, Policy: "warn", Document: []byte(doc)},
				{DeploymentID: ids[3], Status: api.APIChangesNoDocument, Policy: "warn"}} {
				if err := s.SaveDeploymentAPIChanges(ctx, record); err != nil {
					t.Fatal(err)
				}
			}
			breaking.DeploymentID = ids[1]
			replay := breaking
			replay.Status, replay.APIChangeFindings = api.APIChangesClear, state.APIChangeFindings{}
			for _, record := range []state.APIChangeRecord{breaking, replay} {
				if err := s.SaveDeploymentAPIChanges(ctx, record); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.CopyDeploymentAPIChanges(ctx, ids[1], ids[2]); err != nil {
				t.Fatal(err)
			}
			if err := s.CopyDeploymentAPIChanges(ctx, uuid.NewString(), ids[2]); err != nil {
				t.Fatalf("copy of an unchecked original: %v", err)
			}
			for _, id := range ids[1:3] {
				got, err := s.DeploymentAPIChanges(ctx, id)
				if err != nil || got.DeploymentID != id || got.BaselineDeploymentID != ids[0] || got.Status != api.APIChangesBreaking || !got.Accepted ||
					got.Total != 1 || len(got.Changes) != 1 || got.Changes[0].Path != "/{id}" || got.BasePath != "/v1" || got.Literals["/{id}"][0] != "/me" ||
					got.DocumentPath != "openapi.json" || got.Document != nil || got.CreatedAt.IsZero() {
					t.Fatalf("check of %s = %+v, %v", id, got, err)
				}
			}
			for _, id := range ids[:3] {
				if got, err := s.DeploymentAPIDocument(ctx, id); err != nil || string(got) != doc {
					t.Fatalf("document of %s = %s, %v", id, got, err)
				}
			}
			if _, err := s.DeploymentAPIDocument(ctx, ids[3]); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("document of a release without one: %v", err)
			}
			if name != "pg" {
				return
			}
			consumer := uuid.NewString()
			if _, err := pool.Exec(ctx, `INSERT INTO api_consumers (id, account_id, app_id, external_ref, name) VALUES ($1,$2,$3,'acme','Acme')`, consumer, account.ID, app.ID); err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC()
			for _, call := range []struct {
				consumer any
				count    int
				at       time.Time
				refused  bool
			}{{consumer, 4, now.Add(-time.Hour), false}, {consumer, 2, now.Add(-time.Minute), false}, {nil, 3, now.Add(-time.Hour), false},
				{consumer, 50, now.Add(-time.Hour), true}, {consumer, 50, now.Add(-48 * time.Hour), false}} {
				if _, err := pool.Exec(ctx, `INSERT INTO request_telemetry (account_id, app_id, deployment_id, route, method, status, latency_ms, received_at, count, consumer_id, platform_refusal)
					VALUES ($1,$2,$3,'GET /{id}','GET',200,1,$4,$5,$6,$7)`, account.ID, app.ID, ids[0], call.at, call.count, call.consumer, call.refused); err != nil {
					t.Fatal(err)
				}
			}
			calls, err := s.ListAPIRouteCalls(ctx, app.ID, "default", now.Add(-24*time.Hour))
			if err != nil || len(calls) != 2 || calls[0].Requests != 6 || calls[0].Name != "Acme" || calls[0].ConsumerID != consumer || calls[1].Requests != 3 || calls[1].ConsumerID != "" {
				t.Fatalf("calls = %+v, %v", calls, err)
			}
			if calls, err := s.ListAPIRouteCalls(ctx, app.ID, "staging", now.Add(-24*time.Hour)); err != nil || len(calls) != 0 {
				t.Fatalf("calls of another environment = %+v, %v", calls, err)
			}
		})
	}
}
