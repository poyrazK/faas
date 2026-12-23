package state_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAppRollbackTargets(t *testing.T) {
	rollbackRegressionStores(t, func(t *testing.T, s state.Store) {
		ctx := t.Context()
		a, app, old, live := checkedRollbackFixture(t, s, false)
		store := s.(state.AppRollbackTargetStore)
		sidecar := state.DeploymentSidecarLayer{DeploymentID: old.ID, SidecarName: "proxy", StorageKey: "layers/" + old.ID, Bytes: 512, ContentDigest: "sha256:" + strings.Repeat("1", 64)}
		if _, err := s.SetDeploymentSidecarLayer(ctx, sidecar); err != nil {
			t.Fatal(err)
		}
		inventory, err := store.AppRollbackArtifacts(ctx, a.ID, app.ID, old.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.AppRollbackArtifacts(ctx, a.ID, uuid.NewString(), old.ID); err == nil {
			t.Fatal("accepted cross-app hold")
		}
		if _, err := store.ProtectAppRollback(ctx, a.ID, app.ID, old.ID, api.AppRollbackProtectionMaxSeconds+1, inventory); !errors.Is(err, state.ErrInvalidArgument) {
			t.Fatalf("ttl: %v", err)
		}
		changed := append([]state.ProjectRollbackProtectionArtifact{}, inventory...)
		changed[0].Bytes++
		if _, err := store.ProtectAppRollback(ctx, a.ID, app.ID, old.ID, 60, changed); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("inventory drift: %v", err)
		}
		hold, err := store.ProtectAppRollback(ctx, a.ID, app.ID, old.ID, 3600, inventory)
		if err != nil || hold.ManualUntil == nil || hold.LayerBytes != 4608 {
			t.Fatalf("hold %+v: %v", hold, err)
		}
		if err := s.ClearDeployment(ctx, old.ID, "operator"); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("cleared held deployment: %v", err)
		}
		shorter, err := store.ProtectAppRollback(ctx, a.ID, app.ID, old.ID, 30, inventory)
		if err != nil || shorter.ManualUntil == nil || shorter.ManualUntil.Before(hold.ManualUntil.Truncate(time.Microsecond)) {
			t.Fatalf("shortened hold %+v: %v", shorter, err)
		}
		if err := store.RecordAppRollbackHealth(ctx, a.ID, app.ID, old.ID, "promotion", true, time.Now()); !errors.Is(err, state.ErrCheckedRollbackChanged) {
			t.Fatalf("accepted superseded evidence: %v", err)
		}
		observe := func(ok bool, at time.Time) {
			t.Helper()
			if err := store.RecordAppRollbackHealth(ctx, a.ID, app.ID, live.ID, "promotion", ok, at); err != nil {
				t.Fatalf("observe %s %d: %v", live.RolloutState, live.TrafficPercent, err)
			}
		}
		first := time.Now().UTC()
		observe(true, first)
		observe(false, time.Now())
		observe(true, first)
		list, err := store.AppRollbackTargets(ctx, a.ID, app.ID, live.ID)
		if err != nil || list.LastHealthyDeploymentID != "" || len(list.Targets) != 1 || list.Targets[0].Health != "unknown" {
			t.Fatalf("manual hold became healthy: %+v %v", list, err)
		}
		deploy := func() state.Deployment {
			t.Helper()
			d, err := s.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("3", 64), Scope: "default", Status: state.DeployPending, TrafficPercent: 100})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.SetDeploymentRootfs(ctx, d.ID, "/test/"+d.ID, "test/"+d.ID, 4096); err != nil {
				t.Fatal(err)
			}
			if err := s.MarkDeploymentLive(ctx, d.ID); err != nil {
				t.Fatal(err)
			}
			return d
		}
		next := deploy()
		list, err = store.AppRollbackTargets(ctx, a.ID, app.ID, next.ID)
		if err != nil || list.LastHealthyDeploymentID != "" || list.Targets[0].Health != "failed" || list.Targets[0].AutomaticUntil != nil {
			t.Fatalf("old success reused: %+v %v", list, err)
		}
		if err := store.RecordAppRollbackHealth(ctx, a.ID, app.ID, next.ID, "route_monitor", true, time.Now()); err != nil {
			t.Fatal(err)
		}
		var current state.Deployment
		for i := 0; i < 12; i++ {
			current = deploy()
		}
		page, err := store.AppRollbackTargetsPage(ctx, a.ID, app.ID, current.ID, 0, nil)
		if err != nil || len(page.Targets) != 10 || page.NextBeforeRevision <= 0 || !strings.HasSuffix(page.NextCursor, ":"+next.ID) || page.LastHealthyDeploymentID != next.ID {
			t.Fatalf("first page: %+v %v", page, err)
		}
		seen := make(map[string]bool)
		for _, target := range page.Targets {
			seen[target.DeploymentID] = true
		}
		if !seen[next.ID] {
			t.Fatal("first page skipped the older last-healthy target")
		}
		more, err := store.AppRollbackTargetsPage(ctx, a.ID, app.ID, current.ID, page.NextBeforeRevision, &next.ID)
		if err != nil || more.NextBeforeRevision != 0 || more.CurrentDeploymentID != current.ID || more.LastHealthyDeploymentID != next.ID {
			t.Fatalf("second page: %+v %v", more, err)
		}
		numeric, err := store.AppRollbackTargetsPage(ctx, a.ID, app.ID, current.ID, page.NextBeforeRevision, nil)
		if err != nil || !reflect.DeepEqual(more, numeric) {
			t.Fatalf("numeric continuation differs from cursor: %+v %v", numeric, err)
		}
		for _, target := range more.Targets {
			if seen[target.DeploymentID] || target.Revision >= page.NextBeforeRevision {
				t.Fatalf("unexpected second-page target: %+v", target)
			}
			seen[target.DeploymentID] = true
		}
		if !seen[old.ID] {
			t.Fatal("paging lost the manually protected target")
		}
		if _, err := s.ClearObsoleteDeployments(ctx, app.ID, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		list, err = store.AppRollbackTargets(ctx, a.ID, app.ID, current.ID)
		if err != nil || list.LastHealthyDeploymentID != next.ID {
			t.Fatalf("missing last healthy: %+v %v", list, err)
		}
		for _, id := range []string{old.ID, next.ID} {
			if _, err := store.AppRollbackArtifacts(ctx, a.ID, app.ID, id); err != nil {
				t.Fatalf("lost deployment: %v", err)
			}
			for _, key := range []string{"test/" + id, "sigs/test/" + id + ".sig"} {
				if _, claimed, err := s.(state.LayerArtifactRetentionStore).ClaimLayerArtifactDeletion(ctx, key); err != nil || claimed {
					t.Fatalf("claim %s: %v %v", key, claimed, err)
				}
			}
		}
		for _, key := range []string{sidecar.StorageKey, "sigs/" + sidecar.StorageKey + ".sig"} {
			if _, claimed, err := s.(state.LayerArtifactRetentionStore).ClaimLayerArtifactDeletion(ctx, key); err != nil || claimed {
				t.Fatalf("sidecar %s: %v %v", key, claimed, err)
			}
		}
		checked := s.(state.CheckedRollbackStore)
		if _, err := s.SetDeploymentSidecarLayer(ctx, state.DeploymentSidecarLayer{DeploymentID: old.ID, SidecarName: "another", StorageKey: "other/" + old.ID, Bytes: 128, ContentDigest: "sha256:" + strings.Repeat("2", 64)}); err != nil {
			t.Fatal(err)
		}
		if _, err := store.AppRollbackArtifacts(ctx, a.ID, app.ID, old.ID); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("transferred protection to changed layers: %v", err)
		}
		if _, err := checked.CreateCheckedRollback(state.WithLastHealthyRollback(ctx, inventory), a.ID, app.ID, old.ID, current.ID, ""); !errors.Is(err, state.ErrCheckedRollbackChanged) {
			t.Fatalf("accepted unverified target: %v", err)
		}
		verified, err := store.AppRollbackArtifacts(ctx, a.ID, app.ID, next.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := checked.CreateCheckedRollback(state.WithLastHealthyRollback(ctx, verified), a.ID, app.ID, next.ID, current.ID, ""); err != nil {
			t.Fatalf("last healthy: %v", err)
		}
	})
}

func TestQueuedRollbackFailureAppliesAfterTargetIsSuperseded(t *testing.T) {
	rollbackRegressionStores(t, func(t *testing.T, s state.Store) {
		ctx := t.Context()
		a, app, _, target := checkedRollbackFixture(t, s, false)
		targets := s.(state.AppRollbackTargetStore)
		delivery := s.(state.AppRollbackHealthDeliveryStore)
		healthyAt := time.Now().UTC()
		if err := targets.RecordAppRollbackHealth(ctx, a.ID, app.ID, target.ID, "promotion", true, healthyAt); err != nil {
			t.Fatal(err)
		}
		successor, err := s.CreateDeployment(ctx, state.Deployment{
			AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("3", 64),
			Scope: api.DefaultEnvScope, Status: state.DeployPending, TrafficPercent: 100,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetDeploymentRootfs(ctx, successor.ID, "/test/"+successor.ID, "test/"+successor.ID, 4096); err != nil {
			t.Fatal(err)
		}
		observed := time.Now().UTC()
		if err := s.MarkDeploymentLive(ctx, successor.ID); err != nil {
			t.Fatal(err)
		}
		if err := delivery.ApplyAppRollbackHealthDelivery(ctx, state.AppRollbackHealthDelivery{
			AccountID: a.ID, AppID: app.ID, DeploymentID: target.ID, Source: "database_switch", ObservedAt: observed,
		}); err != nil {
			t.Fatal(err)
		}
		list, err := targets.AppRollbackTargets(ctx, a.ID, app.ID, successor.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, result := range list.Targets {
			if result.DeploymentID == target.ID {
				if result.Health != "failed" || result.AutomaticUntil != nil {
					t.Fatalf("queued failure did not clear superseded target's hold: %+v", result)
				}
				return
			}
		}
		t.Fatalf("superseded target not found: %+v", list)
	})
}
