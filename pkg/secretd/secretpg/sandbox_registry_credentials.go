package secretpg

import (
	"context"
	"fmt"

	"github.com/onebox-faas/faas/pkg/secretd"
	"github.com/onebox-faas/faas/pkg/secretd/secretpg/sqlc"
)

var _ secretd.SandboxRegistryCredentialStore = (*Store)(nil)

// RecordSandboxRegistryCredentialSeal implements
// secretd.SandboxRegistryCredentialStore.
func (s *Store) RecordSandboxRegistryCredentialSeal(ctx context.Context, accountID, projectID, registry, credentialSet, createdBy string) error {
	account, err := pgUUID(accountID)
	if err != nil {
		return err
	}
	project, err := pgUUID(projectID)
	if err != nil {
		return err
	}
	set, err := pgUUID(credentialSet)
	if err != nil {
		return err
	}
	if err := s.q.InsertSandboxRegistryCredentialSealAudit(ctx, s.db, sqlc.InsertSandboxRegistryCredentialSealAuditParams{AccountID: account,
		ProjectID: project, Registry: registry, CredentialSet: set, CreatedBy: createdBy}); err != nil {
		return fmt.Errorf("secretpg: record sandbox registry credential seal: %w", err)
	}
	return nil
}
