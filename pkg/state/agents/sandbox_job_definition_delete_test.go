package agents_test

import (
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

// Deleting a definition frees its name: every revision, draft and
// publication goes, and the next save starts at revision 1. Protected
// definitions and ones a stored workflow or an unfinished job uses stay.
func TestDeleteSandboxJobDefinition(t *testing.T) {
	ctx := t.Context()
	pool := open(t)
	s := agents.New(pool)
	spec := func(cmd string) api.CreateSandboxJobRequest {
		return api.CreateSandboxJobRequest{Command: []string{cmd}}
	}
	save := func(name, cmd string) api.SandboxJobDefinition {
		t.Helper()
		def, err := s.PutSandboxJobDefinition(ctx, account, name, spec(cmd))
		if err != nil {
			t.Fatal(err)
		}
		return def
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}

	save("ci", "one")
	save("ci", "two")
	if _, err := s.PutSandboxJobDefinitionDraft(ctx, account, "ci", spec("three")); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSandboxJobDefinition(ctx, account, "ci"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := s.SandboxJobDefinition(ctx, account, "ci", 0); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("read after delete: %v", err)
	}
	var left int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM sandbox_job_definitions WHERE name='ci')
		+ (SELECT count(*) FROM sandbox_job_definition_drafts WHERE name='ci')
		+ (SELECT count(*) FROM sandbox_job_definition_publications WHERE name='ci')`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("rows left after delete: %d, %v", left, err)
	}
	if again := save("ci", "four"); again.Revision != 1 {
		t.Fatalf("saved again at revision %d, want 1", again.Revision)
	}
	if err := s.DeleteSandboxJobDefinition(ctx, account, "missing"); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("delete a missing definition: %v", err)
	}

	save("guarded", "x")
	if err := s.SetSandboxJobDefinitionProtection(ctx, account, "guarded", &api.SandboxJobDefinitionProtection{RequireDraft: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSandboxJobDefinition(ctx, account, "guarded"); !errors.Is(err, agents.ErrSandboxJobDefinitionProtected) {
		t.Fatalf("delete a protected definition: %v", err)
	}

	app := "6c0b1d55-0f0e-4b6f-9c1e-2a4c8d1e7f30"
	exec(`INSERT INTO apps (id, account_id, slug) VALUES ($1, $2, 'ci-app')`, app, account)
	save("drafted", "x")
	exec(`INSERT INTO stored_workflows (app_id, name, draft) VALUES ($1, 'w1', '{"name":"w1","steps":[{"name":"s","sandbox":{"definition":"drafted"}}]}')`, app)
	save("published", "x")
	exec(`INSERT INTO stored_workflows (app_id, name, draft, published) VALUES ($1, 'w2', '{"name":"w2","steps":[]}',
		'{"name":"w2","steps":[{"name":"a"},{"name":"s","sandbox":{"definition":"published","revision":1}}]}')`, app)
	save("elsewhere", "x")
	other := "7d1c2e66-1f1f-4c70-8d2f-3b5d9e2f8a41"
	exec(`INSERT INTO apps (id, account_id, slug) VALUES ($1, gen_random_uuid(), 'theirs')`, other)
	exec(`INSERT INTO stored_workflows (app_id, name, draft) VALUES ($1, 'w3', '{"name":"w3","steps":[{"name":"s","sandbox":{"definition":"elsewhere"}}]}')`, other)
	for _, name := range []string{"drafted", "published"} {
		if err := s.DeleteSandboxJobDefinition(ctx, account, name); !errors.Is(err, agents.ErrSandboxJobDefinitionInUse) {
			t.Fatalf("delete %s, named by a stored workflow: %v", name, err)
		}
	}
	if err := s.DeleteSandboxJobDefinition(ctx, account, "elsewhere"); err != nil {
		t.Fatalf("another account's workflow blocked the delete: %v", err)
	}

	def := save("running", "x")
	req := agents.SandboxJobInput{CreateSandboxJobRequest: spec("x"), Definition: &def.SandboxJobDefinitionRef}
	job, err := s.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{QueuedMax: 1}), "running", req, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSandboxJobDefinition(ctx, account, "running"); !errors.Is(err, agents.ErrSandboxJobDefinitionInUse) {
		t.Fatalf("delete a definition an unfinished job runs: %v", err)
	}
	exec(`UPDATE sandbox_jobs SET state='succeeded' WHERE id=$1`, job.ID)
	if err := s.DeleteSandboxJobDefinition(ctx, account, "running"); err != nil {
		t.Fatalf("delete after the job finished: %v", err)
	}
}
