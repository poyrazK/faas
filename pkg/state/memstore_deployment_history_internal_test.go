package state

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/cursor"
)

// Several MemStore paths assign m.deployments directly instead of going
// through putDeploymentAtLocked. A row written that way after a cut must
// stay out of the pinned walk, and one written before it must stay in.
func TestMemDeploymentHistorySnapshotDirectWrites(t *testing.T) {
	m := NewMemStore()
	ctx := t.Context()
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	direct := func(id string, stamp time.Time) {
		m.mu.Lock()
		m.deployments[id] = Deployment{ID: id, AppID: "app", CreatedAt: stamp}
		m.mu.Unlock()
	}
	direct("before", at)
	history, token, err := m.DeploymentHistorySnapshot(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	direct("after", at.Add(-time.Hour))
	page, err := history.ListAppDeploymentPage(ctx, "app", cursor.Key{}, 10)
	if err != nil || len(page) != 1 || page[0].ID != "before" {
		t.Fatalf("pinned walk = %+v, %v", page, err)
	}
	resumed, _, err := m.DeploymentHistorySnapshot(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	if page, err := resumed.ListAppDeploymentPage(ctx, "app", cursor.Key{}, 10); err != nil || len(page) != 1 {
		t.Fatalf("resumed walk = %+v, %v", page, err)
	}
	if page, err := m.ListAppDeploymentPage(ctx, "app", cursor.Key{}, 10); err != nil || len(page) != 2 {
		t.Fatalf("live walk = %+v, %v", page, err)
	}
}
