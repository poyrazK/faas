package state

import (
	"context"
	"crypto/sha256"
)

func cacheCheckDigest(nonce, ruleID, host, method, requestURI string) [sha256.Size]byte {
	return sha256.Sum256([]byte(nonce + "\x00" + ruleID + "\x00" + host + "\x00" + method + "\x00" + requestURI))
}

// AuthorizeCacheCheck creates a single-use grant for one anonymous request.
func (s *PgStore) AuthorizeCacheCheck(ctx context.Context, nonce, ruleID, host, method, requestURI string) error {
	digest := cacheCheckDigest(nonce, ruleID, host, method, requestURI)
	_, err := s.pool.Exec(ctx, `INSERT INTO response_cache_check_grants (digest) VALUES ($1)`, digest[:])
	return err
}

// ConsumeCacheCheck validates and removes a grant across all gateways.
func (s *PgStore) ConsumeCacheCheck(ctx context.Context, nonce, ruleID, host, method, requestURI string) (bool, error) {
	digest := cacheCheckDigest(nonce, ruleID, host, method, requestURI)
	tag, err := s.pool.Exec(ctx, `DELETE FROM response_cache_check_grants WHERE digest = $1 AND expires_at > clock_timestamp()`, digest[:])
	return tag.RowsAffected() == 1, err
}
