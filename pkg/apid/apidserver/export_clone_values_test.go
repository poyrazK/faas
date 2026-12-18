package apidserver

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/apid/dataapimcp"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

// CloneProductionHostsForTest maps the project's production hosts to apps.
func (s *server) CloneProductionHostsForTest(ctx context.Context, op state.ProjectEnvironmentCloneOperation) (map[string]string, error) {
	return s.cloneProductionHosts(ctx, op)
}

// CloneValueFingerprintForTest fingerprints a value as app secrets are.
func CloneValueFingerprintForTest(value string) (string, error) {
	return secretbox.ValueFingerprint([]byte(value), hostHMACKeyBytes())
}

// ConfigureDataAPIMCPForTest wires the MCP key store over pool.
func (s *server) ConfigureDataAPIMCPForTest(pool *pgxpool.Pool) { s.configureDataAPIMCP(pool) }

// DataAPIMCPKeysForTest is the MCP key store of environmentID, "" for
// production.
func (s *server) DataAPIMCPKeysForTest(environmentID string) dataapimcp.KeyStore {
	if environmentID == "" {
		return s.dataAPIMCPKeys
	}
	return s.dataAPIMCPEnvironmentKeys(environmentID)
}

// SealDataAPIMCPKeyForTest and OpenDataAPIMCPKeyForTest seal and open an MCP
// key as the handler does.
func (s *server) SealDataAPIMCPKeyForTest(namespace string, key []byte) ([]byte, error) {
	return s.dataAPIMCPHandler().Seal(namespace, key)
}

func (s *server) OpenDataAPIMCPKeyForTest(ctx context.Context, sealed []byte) (string, []byte, error) {
	return s.dataAPIMCPHandler().Open(ctx, sealed)
}
