// adr: 20261129120000 — a session keeps its sealed secrets and names, a
// fork inherits them, a source resolves its installation at admission and
// records the commit agentd fetched, and kept archives are found by commit
// and swept once unused.
package agents_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxSecretsAndSource(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	if _, err := s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Source: &agents.SandboxSource{Repository: "acme/app"}})); !errors.Is(err, agents.ErrCheckoutUnavailable) {
		t.Fatalf("a source without an installation = %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO github_installations (account_id, installation_id) VALUES ($1, 41), ($1, 42)`, account); err != nil {
		t.Fatal(err)
	}
	sb := admitSandbox(t, s, agents.SandboxAdmission{IdleTimeoutSec: 120, SecretsSealed: []byte("sealed"), SecretNames: []string{"API_KEY", "DB_URL"},
		Source: &agents.SandboxSource{Repository: "acme/app", Ref: "main"}})
	if !slices.Equal(sb.SecretNames, []string{"API_KEY", "DB_URL"}) || sb.Source == nil || sb.Source.Repository != "acme/app" ||
		sb.Source.Ref != "main" || sb.Source.InstallationID == 0 || sb.Source.Commit != "" {
		t.Fatalf("session = %+v source %+v", sb, sb.Source)
	}
	claim, found, err := s.ClaimSandbox(ctx, "agentd", "tok-a", ttl, maxLive(5))
	if err != nil || !found || !claim.HasSecrets || claim.Source == nil || claim.Source.InstallationID != sb.Source.InstallationID {
		t.Fatalf("claim = %+v %v %v", claim, found, err)
	}
	commit := strings.Repeat("ab", 20)
	if err := s.RecordSandboxSourceCommit(ctx, sb.ID, "tok-other", commit); !errors.Is(err, agents.ErrLeaseLost) {
		t.Fatalf("another lease recorded the commit: %v", err)
	}
	if err := s.RecordSandboxSourceCommit(ctx, sb.ID, "tok-a", commit); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Sandbox(ctx, account, sb.ID); got.Source == nil || got.Source.Commit != commit {
		t.Fatalf("commit = %+v", got.Source)
	}
	var sealed []byte
	if err := pool.QueryRow(ctx, `SELECT secrets_sealed FROM sandbox_sessions WHERE id=$1`, sb.ID).Scan(&sealed); err != nil || string(sealed) != "sealed" {
		t.Fatalf("sealed = %q %v", sealed, err)
	}
	plain := admitSandbox(t, s, agents.SandboxAdmission{IdleTimeoutSec: 120})
	if plain.SecretNames != nil || plain.Source != nil {
		t.Fatalf("a plain session = %+v", plain)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET secret_names=NULL WHERE id=$1`, sb.ID); err == nil {
		t.Fatal("sealed secrets without names were stored")
	}
}

func TestSandboxForkInheritsSecrets(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	src := admitSandbox(t, s, agents.SandboxAdmission{IdleTimeoutSec: 120, SecretsSealed: []byte("sealed"), SecretNames: []string{"API_KEY"}})
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='ready', node_id='node-a', instance_id='vm' WHERE id=$1`, src.ID); err != nil {
		t.Fatal(err)
	}
	forks, err := s.ForkSandbox(ctx, agents.SandboxForkAdmission{AccountID: account, SourceID: src.ID, Count: 1, Kind: "ephemeral", QueuedMax: 10,
		ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil || len(forks) != 1 {
		t.Fatalf("fork = %v %v", forks, err)
	}
	if !slices.Equal(forks[0].SecretNames, []string{"API_KEY"}) {
		t.Fatalf("fork secret names = %v", forks[0].SecretNames)
	}
}

func TestSandboxSourcesKeptAndSwept(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	commit := strings.Repeat("cd", 20)
	if _, found, err := s.UseSandboxSource(ctx, account, 42, "acme/app", commit); err != nil || found {
		t.Fatalf("nothing kept yet: %v %v", found, err)
	}
	kept := agents.StoredSandboxSource{StorageKey: "agents/workspaces/" + account + "/sources/x.tar.gz", Bytes: 100}
	if err := s.RecordSandboxSource(ctx, account, 42, "acme/app", commit, kept); err != nil {
		t.Fatal(err)
	}
	if got, found, err := s.UseSandboxSource(ctx, account, 42, "acme/app", commit); err != nil || !found || got.StorageKey != kept.StorageKey {
		t.Fatalf("use = %+v %v %v", got, found, err)
	}
	if _, found, _ := s.UseSandboxSource(ctx, other, 42, "acme/app", commit); found {
		t.Fatal("another account found the archive")
	}
	if stale, err := s.StaleSandboxSources(ctx, time.Now().Add(-time.Hour), 10); err != nil || len(stale) != 0 {
		t.Fatalf("a used archive is stale: %v %v", stale, err)
	}
	future := time.Now().Add(time.Hour)
	stale, err := s.StaleSandboxSources(ctx, future, 10)
	if err != nil || len(stale) != 1 || stale[0].StorageKey != kept.StorageKey {
		t.Fatalf("stale = %v %v", stale, err)
	}
	if gone, err := s.DeleteSandboxSource(ctx, stale[0].ID, time.Now().Add(-time.Hour)); err != nil || gone {
		t.Fatalf("an archive used since the cutoff was deleted: %v %v", gone, err)
	}
	if gone, err := s.DeleteSandboxSource(ctx, stale[0].ID, future); err != nil || !gone {
		t.Fatalf("delete = %v %v", gone, err)
	}
}
