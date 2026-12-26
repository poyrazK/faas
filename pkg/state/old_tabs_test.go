//go:build !no_pg

package state_test

import (
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261225160000
func TestOldTabReleases(t *testing.T) {
	pg, ctx, _ := pgWithPool(t)
	for name, s := range map[string]contractTestStore{"mem": state.NewMemStore(), "pg": pg} {
		t.Run(name, func(t *testing.T) {
			account, err := s.CreateAccount(ctx, "tabs-"+uuid.NewString()+"@example.com", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			app, err := s.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "tabs-" + uuid.NewString()[:8], Type: state.AppTypeApp,
				RAMMB: 128, MaxConcurrency: 2, IdleTimeoutS: 60, Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600, OldTabProtection: true}})
			if err != nil {
				t.Fatal(err)
			}
			deploy := func(digest string) string {
				t.Helper()
				dep, err := s.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
					ImageDigest: "sha256:" + digest, Status: state.DeployPending, Scope: "default", TrafficPercent: 100})
				if err != nil {
					t.Fatal(err)
				}
				if err := s.SetDeploymentRootfs(ctx, dep.ID, "/test/"+dep.ID, "test/"+dep.ID, 4096); err != nil {
					t.Fatal(err)
				}
				if err := s.MarkDeploymentLive(ctx, dep.ID); err != nil {
					t.Fatal(err)
				}
				return dep.ID
			}
			check := func(when string, want ...string) {
				t.Helper()
				got, err := s.OldTabReleases(ctx, app.ID, "")
				if err != nil || !slices.Equal(got, want) {
					t.Fatalf("%s: releases = %v, %v; want %v", when, got, err, want)
				}
			}
			first := deploy("tab-1")
			second := deploy("tab-2")
			check("after a deploy", second, first)
			if other, err := s.OldTabReleases(ctx, app.ID, "staging"); err != nil || len(other) != 0 {
				t.Fatalf("another scope lists %v, %v", other, err)
			}
			third := deploy("tab-3")
			// The second release was bad: its tabs must not keep it serving.
			if _, err := s.RecordRollbackRequest(ctx, state.RollbackRecord{AccountID: account.ID, AppID: app.ID, Scope: "default",
				TargetDeploymentID: first, FromDeploymentID: second, Trigger: state.RollbackTriggerManual}); err != nil {
				t.Fatal(err)
			}
			check("after a rollback of the second", third, first)
			// A verified rollback has a receipt of its own.
			fourth := deploy("tab-4")
			checked := s.(state.CheckedRollbackStore)
			op, err := checked.CreateCheckedRollback(ctx, account.ID, app.ID, third, fourth, "bad release")
			if err != nil {
				t.Fatal(err)
			}
			if op.Status == "preparing" {
				if err := s.MarkDeploymentLive(ctx, third); err != nil {
					t.Fatal(err)
				}
				if op, err = checked.GetCheckedRollback(ctx, account.ID, app.ID, op.ID); err != nil {
					t.Fatal(err)
				}
			}
			if op, err = checked.CommitCheckedRollback(ctx, op); err != nil || op.Status != "complete" {
				t.Fatalf("checked rollback = %+v, %v", op, err)
			}
			check("after a verified rollback of the fourth", third, first)
		})
	}
}
