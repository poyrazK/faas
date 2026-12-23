// Package agentartifacts handles immutable private files saved by a hosted agent.
package agentartifacts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
)

// Key contains only server-issued identifiers. Paths and display names
// have no role in object lookup.
func Key(accountID, id string) string { return "agent-artifacts/" + accountID + "/" + id }

func Digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Read verifies every byte before an import can replace a file or a
// download starts sending a response.
func Read(ctx context.Context, store storage.StorageBackend, accountID, id, digest string) ([]byte, error) {
	body, err := store.Get(ctx, Key(accountID, id))
	if err != nil {
		return nil, err
	}
	defer func() { _ = body.Close() }()
	b, err := io.ReadAll(io.LimitReader(body, api.AgentArtifactMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > api.AgentArtifactMaxBytes || Digest(b) != digest {
		return nil, errors.New("artifact integrity check failed")
	}
	return b, nil
}
