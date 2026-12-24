package gpuendpoints

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/onebox-faas/faas/pkg/credhash"
	"github.com/onebox-faas/faas/pkg/gpuendpoints/gpudb"
)

const (
	// TokenPrefix marks an endpoint token, so a leaked one is recognised.
	TokenPrefix = "gre_gpu_"
	// TokensPerEndpoint allows one per caller and room to rotate.
	TokensPerEndpoint = 20

	tokenLength                 = len(TokenPrefix) + 43
	tokenColumn    credhash.Tag = "gpu_endpoint_tokens.token_hash"
	tokenRandBytes              = 32
)

var (
	errStarting = fmt.Errorf("%w: starting", ErrUnavailable)
	errStopped  = fmt.Errorf("%w: stopped", ErrUnavailable)
)

// TokenInfo describes a token. Its value is shown once, when it is made.
type TokenInfo struct {
	Name      string
	CreatedAt time.Time
}

// CreateToken returns a new bearer token for one endpoint.
func (s *Service) CreateToken(ctx context.Context, accountID, endpointID, name string) (string, error) {
	if !namePattern.MatchString(name) {
		return "", fmt.Errorf("%w: token name", ErrInvalid)
	}
	account, endpoint, err := parseIDs(accountID, endpointID)
	if err != nil {
		return "", ErrNotFound
	}
	if _, err := s.store.Get(ctx, accountID, endpointID); err != nil {
		return "", err
	}
	raw := make([]byte, tokenRandBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("gpu endpoints: make token: %w", err)
	}
	token := TokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(token))
	_, err = s.store.queries.InsertToken(ctx, s.store.pool, gpudb.InsertTokenParams{
		ID: uuid.New(), EndpointID: endpoint, AccountID: account, Name: name, Now: s.now(), TokenLimit: TokensPerEndpoint,
		TokenHash: credhash.For(credhash.FamilyOutbound).Store(tokenColumn, sum[:]),
	})
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return "", fmt.Errorf("%w: the endpoint is being deleted or has %d tokens", ErrConflict, TokensPerEndpoint)
	case errors.As(err, &pgErr) && pgErr.ConstraintName == "gpu_endpoint_tokens_name_key":
		return "", fmt.Errorf("%w: the token name is already used", ErrConflict)
	case err != nil:
		return "", fmt.Errorf("gpu endpoints: store token: %w", err)
	}
	return token, nil
}

func (s *Service) ListTokens(ctx context.Context, accountID, endpointID string) ([]TokenInfo, error) {
	if _, err := s.store.Get(ctx, accountID, endpointID); err != nil {
		return nil, err
	}
	account, endpoint, _ := parseIDs(accountID, endpointID)
	rows, err := s.store.queries.ListTokens(ctx, s.store.pool, gpudb.ListTokensParams{EndpointID: endpoint, AccountID: account})
	if err != nil {
		return nil, fmt.Errorf("gpu endpoints: list tokens: %w", err)
	}
	tokens := make([]TokenInfo, 0, len(rows))
	for _, row := range rows {
		tokens = append(tokens, TokenInfo{Name: row.Name, CreatedAt: row.CreatedAt.UTC()})
	}
	return tokens, nil
}

// RevokeToken takes effect within routeTTL at the proxy.
func (s *Service) RevokeToken(ctx context.Context, accountID, endpointID, name string) error {
	account, endpoint, err := parseIDs(accountID, endpointID)
	if err != nil {
		return ErrNotFound
	}
	rows, err := s.store.queries.DeleteToken(ctx, s.store.pool, gpudb.DeleteTokenParams{EndpointID: endpoint, AccountID: account, Name: name})
	if err != nil {
		return fmt.Errorf("gpu endpoints: revoke token: %w", err)
	}
	if rows == 0 {
		return ErrNotFound
	}
	return nil
}

// Route implements RouteSource.
func (s *Service) Route(ctx context.Context, endpointID, token string) (Route, error) {
	id, err := uuid.Parse(endpointID)
	if err != nil || len(token) != tokenLength || !strings.HasPrefix(token, TokenPrefix) {
		return Route{}, ErrNotFound
	}
	sum := sha256.Sum256([]byte(token))
	row, err := s.store.queries.EndpointByToken(ctx, s.store.pool, gpudb.EndpointByTokenParams{
		EndpointID: id, Hashes: credhash.For(credhash.FamilyOutbound).Lookups(tokenColumn, sum[:]),
	})
	endpoint, err := endpointResult(row, err, "find token")
	if err != nil {
		return Route{}, err
	}
	target, err := s.target(ctx, endpoint)
	return Route{Endpoint: endpoint, Target: target}, err
}
