// adr: 20261202210153
package state_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

type wafEmergencyExclusionTestStore interface {
	state.WAFEmergencyExclusionStore
	CreateAccount(context.Context, string, api.Plan) (state.Account, error)
	CreateApp(context.Context, state.App) (state.App, error)
}

func TestWAFEmergencyExclusionStores(t *testing.T) {
	for _, backend := range []string{"mem", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var s wafEmergencyExclusionTestStore = state.NewMemStore()
			if backend == "postgres" {
				s = state.NewPgStore(pgtest.OpenMigrated(t))
			}
			account, err := s.CreateAccount(ctx, "waf-emergency-"+backend+"@example.test", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			app, err := s.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "waf-em-" + uuid.NewString()[:8], Status: state.AppActive, RAMMB: 256})
			if err != nil {
				t.Fatal(err)
			}

			if added, err := s.AddAppWAFEmergencyExclusion(ctx, app.ID, "GM-0002", account.ID, 2); err != nil || !added {
				t.Fatalf("add = %v, %v", added, err)
			}
			if added, err := s.AddAppWAFEmergencyExclusion(ctx, app.ID, "GM-0002", account.ID, 2); err != nil || added {
				t.Fatalf("add again = %v, %v; want an idempotent no-op", added, err)
			}
			if _, err := s.AddAppWAFEmergencyExclusion(ctx, app.ID, "GM-0001", "", 2); err != nil {
				t.Fatal(err)
			}
			if _, err := s.AddAppWAFEmergencyExclusion(ctx, app.ID, "GM-0003", "", 2); !errors.Is(err, state.ErrWAFEmergencyExclusionLimit) {
				t.Fatalf("third at a limit of 2 = %v, want the limit", err)
			}
			if _, err := s.AddAppWAFEmergencyExclusion(ctx, uuid.NewString(), "GM-0001", "", 2); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("unknown app = %v, want not found", err)
			}

			got, err := s.ListAppWAFEmergencyExclusions(ctx, app.ID)
			if err != nil || len(got) != 2 || got[0].RuleID != "GM-0001" || got[1].RuleID != "GM-0002" ||
				got[1].CreatedBy != account.ID || got[0].CreatedBy != "" || got[1].CreatedAt.IsZero() || got[1].AppID != app.ID {
				t.Fatalf("list = %+v, %v", got, err)
			}

			if removed, err := s.RemoveAppWAFEmergencyExclusion(ctx, app.ID, "GM-0001"); err != nil || !removed {
				t.Fatalf("remove = %v, %v", removed, err)
			}
			if removed, err := s.RemoveAppWAFEmergencyExclusion(ctx, app.ID, "GM-0001"); err != nil || removed {
				t.Fatalf("remove again = %v, %v", removed, err)
			}
			if got, err := s.ListAppWAFEmergencyExclusions(ctx, app.ID); err != nil || len(got) != 1 || got[0].RuleID != "GM-0002" {
				t.Fatalf("list after remove = %+v, %v", got, err)
			}

			// A gateway on authoritative host policy reads the exclusions
			// inside the public host policy snapshot.
			if snap, ok := s.(state.PublicHostPolicySnapshotStore); ok {
				err := snap.WithPublicHostPolicySnapshot(ctx, func(reader state.PublicHostPolicyReader) error {
					er, ok := reader.(state.WAFEmergencyExclusionReader)
					if !ok {
						t.Fatal("the public host policy snapshot cannot read WAF emergency exclusions")
					}
					got, err := er.ListAppWAFEmergencyExclusions(ctx, app.ID)
					if err != nil || len(got) != 1 || got[0].RuleID != "GM-0002" {
						t.Fatalf("snapshot list = %+v, %v", got, err)
					}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
