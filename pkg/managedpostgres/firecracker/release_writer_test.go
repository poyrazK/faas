package firecracker

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

func TestReleaseWriterRetirementStopsOnUnconfirmedRole(t *testing.T) {
	p, sched, _ := newTestProvider(t)
	id := provisionTestDatabase(t, p)
	req := managedpostgres.CredentialRequest{ProviderResourceID: id, BindingID: uuid.NewString(), IdentityKey: "old", Access: managedpostgres.CredentialReadWrite}
	var calls []string
	sched.mu.Lock()
	sched.adminRun = func(sql string) (*scheddpb.DatabaseAdminResponse, error) {
		calls = append(calls, sql)
		return &scheddpb.DatabaseAdminResponse{ErrorCode: "sql_failed", Sqlstate: "P0001"}, nil
	}
	sched.mu.Unlock()
	_, err := p.RetireReleaseWriter(context.Background(), req)
	if !errors.Is(err, managedpostgres.ErrConflict) || len(calls) != 1 ||
		!strings.Contains(calls[0], "remote_apply") || strings.Contains(calls[0], "pg_terminate_backend") {
		t.Fatalf("uncertain retirement must stop before draining: %v, %d calls", err, len(calls))
	}

	req.Access = managedpostgres.CredentialMigration
	if _, err := p.RetireReleaseWriter(context.Background(), req); !errors.Is(err, managedpostgres.ErrInvalid) || len(calls) != 1 {
		t.Fatalf("migration identity must be rejected before any admin call: %v", err)
	}
}
