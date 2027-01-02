package agentcontexts_test

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

const (
	acct  = "11111111-1111-1111-1111-111111111111"
	other = "22222222-2222-2222-2222-222222222222"
	free  = "33333333-3333-3333-3333-333333333333"
)

// open applies the agent context migration over a minimal accounts table, so
// the store runs against the real constraints without the full schema.
func open(t *testing.T) (*agentcontexts.Store, *pgxpool.Pool) {
	t.Helper()
	pool := pgtest.Open(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `CREATE TABLE accounts (id uuid PRIMARY KEY, plan text NOT NULL DEFAULT 'pro', status text NOT NULL DEFAULT 'active');
		INSERT INTO accounts (id) VALUES ('`+acct+`'), ('`+other+`'), ('`+free+`');
		CREATE TABLE apps (id uuid PRIMARY KEY, account_id uuid NOT NULL, slug text NOT NULL, status text NOT NULL DEFAULT 'running');
		CREATE TABLE outbound_integrations (id uuid PRIMARY KEY, account_id uuid, name text NOT NULL, ai_provider text);
		CREATE TABLE outbound_app_bindings (account_id uuid NOT NULL, app_id uuid NOT NULL, integration_id uuid NOT NULL,
			PRIMARY KEY (app_id, integration_id));
		CREATE TABLE agents (id uuid PRIMARY KEY, account_id uuid NOT NULL, name text NOT NULL, state text NOT NULL DEFAULT 'active');
		CREATE TABLE agent_runs (id uuid PRIMARY KEY, account_id uuid, agent_id uuid, state text NOT NULL DEFAULT 'queued', outcome_message text);
		CREATE TABLE github_installations (account_id uuid NOT NULL, installation_id bigint NOT NULL, sealed_at timestamptz NOT NULL DEFAULT now());`); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"20261222214633100_agent_context_packages.sql", "20261224200337100_agent_context_git_sync.sql",
		"20261224200337200_agent_context_agent_bindings.sql", "20261226010000100_agent_context_checks.sql",
		"20261226020000100_agent_context_proposal_pull_requests.sql",
		"20261226020000200_agent_context_proposal_pull_requests_validate.sql",
		"20261226030000100_agent_context_semantic_search.sql", "20270101115416100_agent_context_suggestions.sql",
		"20270101115416200_agent_context_suggestion_fixes.sql",
		"20270102130000100_agent_context_saved_tests.sql", "20270102130000200_agent_context_automatic_suites.sql"} {
		raw, err := migrations.FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		up, _, _ := strings.Cut(string(raw), "-- +goose Down")
		if _, err := pool.Exec(ctx, up); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
	}
	return agentcontexts.New(pool), pool
}

func bundle(t *testing.T, name string, files map[string]string) agentcontext.Bundle {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for p, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: p, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(body))
	}
	tw.Close()
	b, err := agentcontext.ReadArchive(name, &buf)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// adr: 20261218233807 §1 — pushing the latest bundle again with live makes
// that version live instead of answering unchanged.
func TestPushIdenticalWithLivePromotes(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	v1 := map[string]string{"instructions/rules.md": "one\n"}
	v2 := map[string]string{"instructions/rules.md": "two\n"}
	if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "promote", v1), "", false); err != nil {
		t.Fatal(err)
	}
	if r, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "promote", v2), "", false); err != nil || r.Version.Live {
		t.Fatalf("second push = %+v, %v", r, err)
	}
	r, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "promote", v2), "", true)
	if err != nil || r.Created || r.Version.Version != 2 || !r.Version.Live {
		t.Fatalf("identical push with live = %+v, %v", r, err)
	}
	pkg, err := s.Get(ctx, acct, "promote")
	if err != nil || *pkg.LiveVersion != 2 || pkg.PreviousLiveVersion == nil || *pkg.PreviousLiveVersion != 1 || pkg.LatestVersion != 2 {
		t.Fatalf("package = %+v, %v", pkg, err)
	}
}

func TestPushVersionsLiveRollbackDelete(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()

	r1, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "frontend", map[string]string{
		"context.yaml":          "description: Frontend\n",
		"instructions/rules.md": "# Rules\nUse Dialog.\n",
		"knowledge/ui.md":       "ui",
	}), "first", false)
	if err != nil {
		t.Fatal(err)
	}
	if !r1.Created || r1.Version.Version != 1 || !r1.Version.Live || len(r1.Version.Files) != 2 || r1.Version.Note != "first" {
		t.Fatalf("first push = %+v", r1)
	}
	// Identical push: unchanged.
	again, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "frontend", map[string]string{
		"context.yaml":          "description: Frontend\n",
		"knowledge/ui.md":       "ui",
		"instructions/rules.md": "# Rules\nUse Dialog.\n",
	}), "ignored", true)
	if err != nil || again.Created || again.Version.Version != 1 {
		t.Fatalf("identical push = %+v, %v", again, err)
	}
	// Second version is not live unless asked.
	r2, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "frontend", map[string]string{
		"context.yaml":          "description: Frontend v2\n",
		"instructions/rules.md": "# Rules\nUse Dialog. Never custom modals.\n",
		"knowledge/ui.md":       "ui",
		"examples/good.md":      "good",
	}), "", false)
	if err != nil || r2.Version.Version != 2 || r2.Version.Live {
		t.Fatalf("second push = %+v, %v", r2, err)
	}
	pkg, err := s.Get(ctx, acct, "frontend")
	if err != nil || *pkg.LiveVersion != 1 || pkg.LatestVersion != 2 || pkg.Versions != 2 || pkg.Description != "Frontend v2" {
		t.Fatalf("package = %+v, %v", pkg, err)
	}
	// The unchanged file is stored once.
	var blobs int
	pool.QueryRow(ctx, `SELECT count(*) FROM agent_context_blobs WHERE account_id = $1`, acct).Scan(&blobs)
	if blobs != 4 {
		t.Fatalf("blobs = %d, want 4 (rules v1, rules v2, ui, good)", blobs)
	}

	d, err := s.Diff(ctx, acct, "frontend", 1, 2)
	if err != nil || fmt.Sprint(d.Added, d.Changed, d.Removed, d.ManifestChanged) != "[examples/good.md] [instructions/rules.md] [] true" {
		t.Fatalf("diff = %+v, %v", d, err)
	}

	if pkg, err = s.SetLive(ctx, acct, "frontend", 2); err != nil || *pkg.LiveVersion != 2 || *pkg.PreviousLiveVersion != 1 {
		t.Fatalf("set live = %+v, %v", pkg, err)
	}
	if _, err := s.SetLive(ctx, acct, "frontend", 9); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("set live missing version: %v", err)
	}
	if pkg, err = s.Rollback(ctx, acct, "frontend"); err != nil || *pkg.LiveVersion != 1 || *pkg.PreviousLiveVersion != 2 {
		t.Fatalf("rollback = %+v, %v", pkg, err)
	}
	live, err := s.Version(ctx, acct, "frontend", 0)
	if err != nil || live.Version != 1 || !live.Live || !strings.Contains(live.Files[0].Path, "rules") {
		t.Fatalf("live version = %+v, %v", live, err)
	}
	vs, err := s.Versions(ctx, acct, "frontend")
	if err != nil || len(vs) != 2 || vs[0].Version != 2 || !vs[0].PreviousLive || vs[0].Files != nil {
		t.Fatalf("versions = %+v, %v", vs, err)
	}

	// Another account sees nothing.
	if _, err := s.Get(ctx, other, "frontend"); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("other account: %v", err)
	}
	if list, _ := s.List(ctx, other); len(list) != 0 {
		t.Fatalf("other account lists %v", list)
	}

	if err := s.Delete(ctx, acct, "frontend"); err != nil {
		t.Fatal(err)
	}
	pool.QueryRow(ctx, `SELECT count(*) FROM agent_context_blobs WHERE account_id = $1`, acct).Scan(&blobs)
	if blobs != 0 {
		t.Fatalf("blobs after delete = %d", blobs)
	}
	if _, err := s.Rollback(ctx, acct, "frontend"); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("rollback deleted: %v", err)
	}
}

func TestPushLimits(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if _, err := s.Push(ctx, free, api.PlanFree, bundle(t, "p", map[string]string{"a.md": "a"}), "", false); !errors.Is(err, agentcontexts.ErrPackagesLimit) {
		t.Fatalf("free plan: %v", err)
	}
	hobby, _ := api.LimitsFor(api.PlanHobby)
	for i := 0; i < hobby.AgentContextPackagesMax; i++ {
		if _, err := s.Push(ctx, acct, api.PlanHobby, bundle(t, fmt.Sprintf("p%d", i), map[string]string{"a.md": "a"}), "", false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Push(ctx, acct, api.PlanHobby, bundle(t, "one-more", map[string]string{"a.md": "a"}), "", false); !errors.Is(err, agentcontexts.ErrPackagesLimit) {
		t.Fatalf("package count: %v", err)
	}
	// Storage: Hobby stores 64 MiB of distinct bytes; 5 distinct 15 MiB files exceed it.
	big := strings.Repeat("x", 15<<20)
	var err error
	for i := 0; i < 5 && err == nil; i++ {
		_, err = s.Push(ctx, other, api.PlanHobby, bundle(t, "big", map[string]string{"a.md": big + fmt.Sprint(i)}), "", false)
	}
	if !errors.Is(err, agentcontexts.ErrStorageLimit) {
		t.Fatalf("storage limit: %v", err)
	}
}

func TestPruneKeepsLiveAndPrevious(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	push := func(i int, live bool) {
		t.Helper()
		if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "p", map[string]string{"a.md": fmt.Sprint("v", i)}), "", live); err != nil {
			t.Fatal(err)
		}
	}
	push(1, false) // live
	push(2, true)  // live; 1 previous
	// adr: 20261218233807 amendment 9 — an app binding pinned to version 3
	// (the one pruning would take) keeps it.
	const app, integration = "cccccccc-0000-0000-0000-000000000001", "cccccccc-0000-0000-0000-000000000002"
	if _, err := pool.Exec(ctx, `INSERT INTO outbound_app_bindings (account_id, app_id, integration_id) VALUES ($1, $2, $3)`, acct, app, integration); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO agent_context_bindings (app_id, integration_id, account_id, package, version) VALUES ($2, $3, $1, 'p', 3)`,
		acct, app, integration); err != nil {
		t.Fatal(err)
	}
	for i := 3; i <= api.AgentContextVersionsMax+3; i++ {
		push(i, false)
	}
	var n, minV int
	pool.QueryRow(ctx, `SELECT count(*), min(version) FROM agent_context_package_versions`).Scan(&n, &minV)
	if n != api.AgentContextVersionsMax+3 || minV != 1 {
		t.Fatalf("versions kept = %d (min %d)", n, minV)
	}
	var v3 int
	pool.QueryRow(ctx, `SELECT count(*) FROM agent_context_package_versions WHERE version = 3`).Scan(&v3)
	if v3 != 1 {
		t.Fatal("version 3, pinned by a binding, was pruned")
	}
	var blobs int
	pool.QueryRow(ctx, `SELECT count(*) FROM agent_context_blobs`).Scan(&blobs)
	if blobs != n {
		t.Fatalf("blobs = %d, want one per kept version (%d)", blobs, n)
	}
}

func TestResolveAndRead(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	mustPush := func(acctID string, b agentcontext.Bundle) {
		t.Helper()
		if _, err := s.Push(ctx, acctID, api.PlanPro, b, "", false); err != nil {
			t.Fatal(err)
		}
	}
	mustPush(acct, bundle(t, "base", map[string]string{"instructions/base.md": "# Base\nWrite tests.\n", "knowledge/go.md": "go"}))
	mustPush(acct, bundle(t, "frontend", map[string]string{
		"context.yaml":             "requires: [base@live]\noverrides: [knowledge/go.md]\nbudget_tokens: 100\n",
		"instructions/frontend.md": "Use the Dialog component for modals.\n",
		"knowledge/go.md":          "frontend go notes",
		"knowledge/navigation.md":  "Mobile navigation uses a drawer.\n",
	}))

	res, err := s.Resolve(ctx, acct, "frontend", 0)
	if err != nil {
		t.Fatal(err)
	}
	if res.ID == "" || len(res.Packages) != 2 || len(res.Files) != 4 || res.BudgetTokens != 100 || res.PinnedTokens == 0 {
		t.Fatalf("resolution = %+v", res)
	}
	again, err := s.Resolve(ctx, acct, "frontend", 1)
	if err != nil || again.ID != res.ID {
		t.Fatalf("same inputs gave %s, want %s (%v)", again.ID, res.ID, err)
	}
	got, err := s.Resolution(ctx, acct, res.ID)
	if err != nil || got.Digest != res.Digest || len(got.Files) != 4 {
		t.Fatalf("stored resolution = %+v, %v", got, err)
	}
	if _, err := s.Resolution(ctx, other, res.ID); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("other account read a resolution: %v", err)
	}
	f, body, err := s.ReadFile(ctx, acct, got, "knowledge/go.md")
	if err != nil || f.Package != "frontend" || string(body) != "frontend go notes" {
		t.Fatalf("read = %+v %q %v", f, body, err)
	}
	if _, _, err := s.ReadFile(ctx, acct, got, "nope.md"); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("missing file: %v", err)
	}
	docs, truncated, err := s.Docs(ctx, acct, got)
	if err != nil || truncated || len(docs) != 4 {
		t.Fatalf("docs = %d %v %v", len(docs), truncated, err)
	}
	hits, _ := agentcontext.Search("drawer navigation", docs, 5)
	if len(hits) == 0 || hits[0].Path != "knowledge/navigation.md" {
		t.Fatalf("hits = %+v", hits)
	}

	// A dependency that is missing fails with the typed problem.
	mustPush(acct, bundle(t, "orphan", map[string]string{"context.yaml": "requires: [ghost@live]\n", "a.md": "a"}))
	var p *agentcontext.Problem
	if _, err := s.Resolve(ctx, acct, "orphan", 0); !errors.As(err, &p) || p.Code != "agent_context_dependency_not_found" {
		t.Fatalf("missing dependency: %v", err)
	}
}
