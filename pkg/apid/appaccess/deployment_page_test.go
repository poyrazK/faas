package appaccess

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

type countedAccountHistory struct {
	state.DeploymentHistoryStore
	reads int
}

func (h *countedAccountHistory) ListAccountDeploymentPage(ctx context.Context, id string, before cursor.Key, limit int) ([]state.Deployment, error) {
	h.reads++
	return h.DeploymentHistoryStore.ListAccountDeploymentPage(ctx, id, before, limit)
}

type countedVisibleHistory struct {
	*countedAccountHistory
	scoped state.VisibleAccountDeploymentHistoryStore
}

func (h countedVisibleHistory) ListVisibleAccountDeploymentPage(ctx context.Context, id string, apps []string, before cursor.Key, limit int) ([]state.Deployment, error) {
	h.reads++
	return h.scoped.ListVisibleAccountDeploymentPage(ctx, id, apps, before, limit)
}

func TestVisibleDeploymentPageAfterOffboarding(t *testing.T) {
	ctx := t.Context()
	store, creator, successor, org, company := fixture(t, state.OrgRoleAdmin)
	personal, err := store.CreateApp(ctx, state.App{AccountID: creator.ID, Slug: "personal-api"})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	create := func(app, id string, stamp time.Time) {
		t.Helper()
		_, err := store.CreateDeployment(ctx, state.Deployment{AppID: app, ID: id, ImageDigest: "sha256:test", Status: state.DeployFailed, CreatedAt: stamp})
		if err != nil {
			t.Fatal(err)
		}
	}
	first, second := strings.Repeat("b", 32), strings.Repeat("a", 32)
	create(personal.ID, first, at)
	create(personal.ID, second, at)
	for i := 1; i <= 300; i++ {
		create(company.ID, "", at.Add(time.Duration(i)*time.Minute))
	}
	if err := store.TransferOrgOwnership(ctx, org.ID, creator.ID, successor.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.RemoveOrgMember(ctx, org.ID, creator.ID); err != nil {
		t.Fatal(err)
	}
	snapshot, _, err := store.DeploymentHistorySnapshot(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		reader    state.DeploymentHistoryStore
		wantReads int
	}{
		{"live", store, 1},
		{"snapshot", snapshot, 1},
		{"older snapshot adapter", snapshot, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &countedAccountHistory{DeploymentHistoryStore: tc.reader}
			var reader state.DeploymentHistoryStore = h
			if tc.wantReads == 1 {
				scoped, ok := tc.reader.(state.VisibleAccountDeploymentHistoryStore)
				if !ok {
					t.Fatal("reader lacks visibility filtering")
				}
				reader = countedVisibleHistory{h, scoped}
			}
			// The compatibility reader scans 1 + 100 + 100 + 100
			// deployments to reach the first personal row.
			var before cursor.Key
			for i, want := range []string{first, second} {
				rows, more, err := VisibleDeploymentPage(ctx, store, creator, creator.ID, reader, before, 1)
				if err != nil || len(rows) != 1 || rows[0].ID != want || i == 0 && !more {
					t.Fatalf("page %d: want %s, got %d rows, more=%v, err=%v", i, want, len(rows), more, err)
				}
				if h.reads != tc.wantReads+i {
					t.Fatalf("page %d: got %d history reads, want %d", i, h.reads, tc.wantReads+i)
				}
				before = cursor.Key{CreatedAt: rows[0].CreatedAt, ID: rows[0].ID}
			}
		})
	}

	// One hidden deployment, followed by two visible rows in a short
	// final batch. A limit of one must still advertise the second row.
	legacy := &countedAccountHistory{DeploymentHistoryStore: snapshot}
	before := cursor.Key{CreatedAt: at.Add(2 * time.Minute)}
	rows, more, err := VisibleDeploymentPage(ctx, store, creator, creator.ID, legacy, before, 1)
	if err != nil || len(rows) != 1 || rows[0].ID != first || !more || legacy.reads != 2 {
		t.Fatalf("truncated final batch: got %d rows, more=%v, reads=%d, err=%v", len(rows), more, legacy.reads, err)
	}
}

func TestVisibleDeploymentPageLegacyTies(t *testing.T) {
	ctx := t.Context()
	store, creator, successor, org, company := fixture(t, state.OrgRoleAdmin)
	personal, err := store.CreateApp(ctx, state.App{AccountID: creator.ID, Slug: "personal-api"})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	visibleID := strings.Repeat("a", 32)
	for _, row := range []state.Deployment{
		{AppID: company.ID, ID: strings.Repeat("c", 32)},
		{AppID: personal.ID, ID: strings.Repeat("b", 32), DeletedAt: &at},
		{AppID: personal.ID, ID: visibleID},
	} {
		row.CreatedAt, row.Status, row.ImageDigest = at, state.DeployFailed, "sha256:test"
		if _, err := store.CreateDeployment(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.TransferOrgOwnership(ctx, org.ID, creator.ID, successor.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.RemoveOrgMember(ctx, org.ID, creator.ID); err != nil {
		t.Fatal(err)
	}
	// Wrap only the original Store interface, without DeploymentHistoryStore.
	legacy := &statetest.Store{Store: store}
	rows, more, err := VisibleDeploymentPage(ctx, legacy, creator, creator.ID, nil, cursor.Key{}, 1)
	if err != nil || len(rows) != 1 || rows[0].ID != visibleID || more {
		t.Fatalf("expected only visible tie, got %d rows, more=%v err=%v", len(rows), more, err)
	}
	rows, more, err = VisibleDeploymentPage(ctx, legacy, creator, creator.ID, nil, cursor.Key{CreatedAt: at}, 1)
	if err != nil || len(rows) != 0 || more {
		t.Fatalf("timestamp cutoff repeated a tie: %d rows, more=%v err=%v", len(rows), more, err)
	}
}

type hiddenDeploymentStore struct {
	Store state.Store
	reads int
}

func (s *hiddenDeploymentStore) ListDeploymentsForAccountPage(_ context.Context, _ string, before time.Time, _ string, limit int) ([]state.Deployment, error) {
	s.reads++
	if before.IsZero() {
		before = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	}
	rows := make([]state.Deployment, limit)
	for i := range rows {
		rows[i] = state.Deployment{ID: "hidden-row", AppID: "hidden", CreatedAt: before.Add(-time.Duration(i+1) * time.Minute)}
	}
	return rows, nil
}

func TestVisibleDeploymentPageBoundsLegacyAdapter(t *testing.T) {
	store, actor, _, _, _ := fixture(t, state.OrgRoleAdmin)
	legacy := &hiddenDeploymentStore{Store: store}
	rows, more, err := VisibleDeploymentPage(t.Context(), statetest.NewStore(legacy), actor, actor.ID, nil, cursor.Key{}, 1)
	if !errors.Is(err, ErrDeploymentScanLimit) || rows != nil || more || legacy.reads != 16 {
		t.Fatalf("got %d rows, more=%v, err=%v after %d reads", len(rows), more, err, legacy.reads)
	}
}
