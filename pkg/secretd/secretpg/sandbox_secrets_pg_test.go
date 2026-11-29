//go:build !no_pg

// adr: 20261129120000
package secretpg_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/secretd"
	"github.com/onebox-faas/faas/pkg/secretd/secretpg"
	"github.com/onebox-faas/faas/pkg/state"
)

// The session lookup behind OpenSandboxSecrets, and its audit.
func TestSandboxSecretsStoreOnPostgres(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	st := state.NewPgStore(pool)
	store := secretpg.New(pool, st)
	ctx := t.Context()

	node, err := st.CreateComputeNode(ctx, state.ComputeNode{
		Name: "sbx-secrets-" + uuid.NewString()[:8], TargetURL: "unix:///run/faas/vmmd.sock",
		VPCPUs: 4, VCPUBudget: 160, MemMB: 8192, AdmissionCeilingMB: 8192, MaxConcurrency: 16, Active: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	account, err := st.CreateAccount(ctx, uuid.NewString()+"@sandbox-secrets.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := store.SandboxSecretsTarget(ctx, uuid.NewString()); !errors.Is(err, secretd.ErrUnknownSandbox) {
		t.Fatalf("unknown session = %v", err)
	}
	if _, err := store.SandboxSecretsTarget(ctx, "not-a-uuid"); !errors.Is(err, secretd.ErrUnknownSandbox) {
		t.Fatalf("malformed id = %v", err)
	}

	// A session without secrets reads back with none.
	plain := uuid.NewString()
	if _, err := pool.Exec(ctx, `insert into sandbox_sessions (id, account_id, preset, ram_mb, idle_timeout_sec, expires_at, state, placed_node_id)
		values ($1, $2, 'base', 512, 60, now() + interval '1 hour', 'starting', $3)`, plain, account.ID, node.ID); err != nil {
		t.Fatal(err)
	}
	got, err := store.SandboxSecretsTarget(ctx, plain)
	if err != nil || got.Sealed != nil || got.AccountID != account.ID || got.PlacedNodeID != node.ID || got.NodeID != "" || got.State != "starting" {
		t.Fatalf("plain session = %+v, %v", got, err)
	}

	// A session with sealed secrets returns the ciphertext as stored.
	sealed := []byte("age-ciphertext")
	session := uuid.NewString()
	if _, err := pool.Exec(ctx, `insert into sandbox_sessions (id, account_id, preset, ram_mb, idle_timeout_sec, expires_at, state, node_id,
		secrets_sealed, secret_names)
		values ($1, $2, 'base', 512, 60, now() + interval '1 hour', 'ready', $3, $4, array['API_KEY'])`, session, account.ID, node.ID, sealed); err != nil {
		t.Fatal(err)
	}
	got, err = store.SandboxSecretsTarget(ctx, session)
	if err != nil || !bytes.Equal(got.Sealed, sealed) || got.NodeID != node.ID || got.State != "ready" {
		t.Fatalf("sealed session = %+v, %v", got, err)
	}
	// Sealed bytes without names breaks the session CHECK.
	if _, err := pool.Exec(ctx, `update sandbox_sessions set secret_names = null where id = $1`, session); err == nil {
		t.Fatal("secrets without names were accepted")
	}

	if err := store.RecordSandboxSecretOpen(ctx, node.ID, session, 1); err != nil {
		t.Fatal(err)
	}
	var entries int
	if err := pool.QueryRow(ctx, `select entries from sandbox_secret_open_audit where node_id = $1 and sandbox_session_id = $2`,
		node.ID, session).Scan(&entries); err != nil || entries != 1 {
		t.Fatalf("audit = %d, %v", entries, err)
	}
	if err := store.RecordSandboxSecretOpen(ctx, "not-a-uuid", session, 1); err == nil {
		t.Fatal("malformed node id recorded")
	}
}
