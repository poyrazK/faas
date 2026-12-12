package state_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261211105719 — a keyless CI trust attaches only to the account's
// active key; a run token authenticates as that key, marked with the token,
// and stops with the key's revocation.
func exerciseAgentGitHubActionsTrusts(t *testing.T, store contractTestStore) {
	t.Helper()
	ctx := context.Background()
	suffix := time.Now().Format("150405.000000")
	acct, err := store.CreateAccount(ctx, "keyless-ci-"+suffix+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	other, err := store.CreateAccount(ctx, "keyless-ci-other-"+suffix+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	_, keyHash, _ := api.GenerateAPIKey()
	key, err := store.CreateAPIKey(ctx, acct.ID, keyHash, "ci-acme-api", []string{api.ScopeAgent, api.ScopeDeployWrite})
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	trust := state.AgentGitHubActionsTrust{KeyID: key.ID, AccountID: acct.ID, Repository: "acme/api", RepositoryID: 101,
		RepositoryOwnerID: 202, WorkflowPath: ".github/workflows/gregale-agent.yml", Ref: "refs/heads/main"}
	if _, err := store.PutAgentGitHubActionsTrust(ctx, state.AgentGitHubActionsTrust{KeyID: key.ID, AccountID: other.ID, Repository: "acme/api",
		RepositoryID: 1, RepositoryOwnerID: 1, WorkflowPath: trust.WorkflowPath, Ref: trust.Ref}); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("another account's trust on the key = %v, want ErrNotFound", err)
	}
	if _, err := store.AgentGitHubActionsTrust(ctx, key.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("trust before put = %v, want ErrNotFound", err)
	}
	put, err := store.PutAgentGitHubActionsTrust(ctx, trust)
	if err != nil || put.WorkflowRef() != "acme/api/.github/workflows/gregale-agent.yml@refs/heads/main" || put.CreatedAt.IsZero() {
		t.Fatalf("PutAgentGitHubActionsTrust = %+v, %v", put, err)
	}
	trust.Ref = "refs/heads/release"
	if put, err = store.PutAgentGitHubActionsTrust(ctx, trust); err != nil || put.Ref != "refs/heads/release" {
		t.Fatalf("replacing the trust = %+v, %v", put, err)
	}
	got, err := store.AgentGitHubActionsTrust(ctx, key.ID)
	if err != nil || got.AccountID != acct.ID || got.RepositoryID != 101 || got.RepositoryOwnerID != 202 || got.Ref != "refs/heads/release" ||
		!slices.Equal(got.KeyScopes, []string{api.ScopeAgent, api.ScopeDeployWrite}) {
		t.Fatalf("AgentGitHubActionsTrust = %+v, %v", got, err)
	}

	plaintext, tokenHash, _ := api.GenerateAgentRunToken()
	tokenID, err := store.InsertOIDCExchangedToken(ctx, &state.OIDCExchangedToken{AccountID: acct.ID, AgentKeyID: key.ID, TokenHash: tokenHash,
		ExpiresAt: time.Now().Add(time.Hour), IssuerURL: "https://token.actions.githubusercontent.com", Subject: "repo:acme/api:ref:refs/heads/release",
		Audience: []string{"gregale"}, Scopes: []string{api.ScopePreviewsRead}})
	if err != nil {
		t.Fatalf("InsertOIDCExchangedToken: %v", err)
	}
	gotAcct, principal, err := store.AuthenticateOIDCBearer(ctx, api.HashAPIKey(plaintext))
	if err != nil || gotAcct.ID != acct.ID || principal.ID != key.ID || principal.AgentRunTokenID != tokenID ||
		len(principal.Scopes) != 2 || principal.Scopes[0] != api.ScopeAgent {
		t.Fatalf("run token principal = %+v (account %s), %v", principal, gotAcct.ID, err)
	}

	// Amendment 1: a narrowed run token gets the key's scopes it also lists:
	// not deploy:write, which it left out, nor sandboxes:write, which the key
	// lacks.
	narrowPlain, narrowHash, _ := api.GenerateAgentRunToken()
	if _, err := store.InsertOIDCExchangedToken(ctx, &state.OIDCExchangedToken{AccountID: acct.ID, AgentKeyID: key.ID, TokenHash: narrowHash,
		ExpiresAt: time.Now().Add(time.Hour), IssuerURL: "https://token.actions.githubusercontent.com", Subject: "repo:acme/api:ref:refs/heads/release",
		Audience: []string{"gregale"}, Scopes: []string{api.ScopePreviewsRead},
		AgentScopes: []string{api.ScopeAgent, api.ScopeSandboxesWrite}}); err != nil {
		t.Fatalf("InsertOIDCExchangedToken (narrowed): %v", err)
	}
	if _, narrowed, err := store.AuthenticateOIDCBearer(ctx, api.HashAPIKey(narrowPlain)); err != nil ||
		!slices.Equal(narrowed.Scopes, []string{api.ScopeAgent}) {
		t.Fatalf("narrowed run token principal scopes = %v, %v", narrowed.Scopes, err)
	}

	if _, err := store.MarkAPIKeyRevoked(ctx, acct.ID, key.ID); err != nil {
		t.Fatalf("MarkAPIKeyRevoked: %v", err)
	}
	if _, refused, err := store.AuthenticateOIDCBearer(ctx, api.HashAPIKey(plaintext)); !errors.Is(err, state.ErrAPIKeyRevoked) || refused.ID != key.ID {
		t.Fatalf("run token of a revoked key = %+v, %v; want ErrAPIKeyRevoked", refused, err)
	}
	if _, err := store.PutAgentGitHubActionsTrust(ctx, trust); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("trust on a revoked key = %v, want ErrNotFound", err)
	}
}

func TestMemStoreAgentGitHubActionsTrusts(t *testing.T) {
	exerciseAgentGitHubActionsTrusts(t, state.NewMemStore())
}

func TestPgStoreAgentGitHubActionsTrusts(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(context.Background(), pool); err != nil {
		t.Fatalf("db.MigrateUp: %v", err)
	}
	exerciseAgentGitHubActionsTrusts(t, state.NewPgStore(pool))
}
