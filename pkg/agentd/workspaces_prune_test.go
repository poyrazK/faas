// adr: 20261223080000
package agentd_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentd"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// expiredStore lists what is left, oldest first, two at a time.
type expiredStore struct {
	agentd.WorkspaceStore
	left []agentstore.ExpiredWorkspace
}

func (s *expiredStore) ExpiredWorkspaces(context.Context) ([]agentstore.ExpiredWorkspace, error) {
	return slices.Clone(s.left[:min(2, len(s.left))]), nil
}

func (s *expiredStore) DeleteWorkspace(_ context.Context, runID string) error {
	s.left = slices.DeleteFunc(s.left, func(w agentstore.ExpiredWorkspace) bool { return w.RunID == runID })
	return nil
}

// stuckBackend refuses to delete one key.
type stuckBackend struct {
	storage.StorageBackend
	deleted []string
}

var errStuck = errors.New("retained")

func (b *stuckBackend) Delete(_ context.Context, key string) error {
	if key == "stuck" {
		return errStuck
	}
	b.deleted = append(b.deleted, key)
	return nil
}

// A replica that keeps no workspaces still deletes the expired ones, and one
// it cannot delete holds up no other.
func TestPruneWorkspacesWithoutKeepingAny(t *testing.T) {
	store := &expiredStore{left: []agentstore.ExpiredWorkspace{{RunID: "1", Key: "stuck"}, {RunID: "2", Key: "b"}, {RunID: "3"}, {RunID: "4", Key: "d"}}}
	backend, opened := &stuckBackend{}, 0
	replica := agentd.New(nil, nil, agentd.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil))).
		WithWorkspaceCleanup(store, func(context.Context) (storage.StorageBackend, error) { opened++; return backend, nil })
	if err := replica.PruneWorkspacesOnce(context.Background()); !errors.Is(err, errStuck) {
		t.Errorf("the failure is not reported: %v", err)
	}
	if len(store.left) != 1 || store.left[0].Key != "stuck" || !slices.Equal(backend.deleted, []string{"b", "d"}) || opened != 1 {
		t.Errorf("left %+v, deleted %v, opened %d times", store.left, backend.deleted, opened)
	}
}
