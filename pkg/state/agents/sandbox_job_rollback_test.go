package agents_test

import (
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxJobDefinitionRollbackAtomic(t *testing.T) {
	ctx := t.Context()
	pool := open(t)
	s := agents.New(pool)
	first := api.CreateSandboxJobRequest{TimeoutSeconds: 60, Steps: []api.SandboxJobStep{
		{Name: "test", Command: []string{"tests"}, Retries: 1, RetryReserveSeconds: 10, RetryMinRuntimeSeconds: 15},
	}, OutputFile: "results.json", Assertions: []api.SandboxJobAssertion{{Field: "score", Operator: "gte", Value: []byte("8e1")}}}
	second := api.CreateSandboxJobRequest{Command: []string{"other"}}
	for i, spec := range []api.CreateSandboxJobRequest{first, second} {
		if d, err := s.PutSandboxJobDefinition(ctx, account, "ci", spec); err != nil || d.Revision != i+1 || d.RestoredFromRevision != 0 {
			t.Fatalf("save %+v %v", d, err)
		}
	}
	req := api.SandboxJobDefinitionRollback{Revision: 1, ExpectedCurrentRevision: 2}
	if _, err := s.RollbackSandboxJobDefinition(ctx, other, "ci", req); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("account isolation %v", err)
	}
	if _, err := s.RollbackSandboxJobDefinition(ctx, account, "missing", req); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("missing definition %v", err)
	}
	type result struct {
		d   api.SandboxJobDefinition
		err error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for range 2 {
		go func() {
			<-start
			d, err := s.RollbackSandboxJobDefinition(ctx, account, "ci", req)
			results <- result{d, err}
		}()
	}
	close(start)
	successes, conflicts := 0, 0
	for range 2 {
		r := <-results
		switch {
		case errors.Is(r.err, agents.ErrSandboxJobDefinitionConflict):
			conflicts++
		case r.err == nil && r.d.Revision == 3 && r.d.RestoredFromRevision == 1 && r.d.Spec.SamePlan(first) && !r.d.CreatedAt.IsZero():
			successes++
		default:
			t.Fatalf("rollback %+v %v", r.d, r.err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("successes %d conflicts %d", successes, conflicts)
	}
	for _, tc := range []struct {
		revision, source int
		spec             api.CreateSandboxJobRequest
	}{{1, 0, first}, {2, 0, second}, {3, 1, first}} {
		d, err := s.SandboxJobDefinition(ctx, account, "ci", tc.revision)
		if err != nil || d.RestoredFromRevision != tc.source || !d.Spec.SamePlan(tc.spec) {
			t.Fatalf("stored %+v %v", d, err)
		}
	}
	// Normal PUT deduplication is independent of the provenance metadata.
	if d, err := s.PutSandboxJobDefinition(ctx, account, "ci", first); err != nil || d.Revision != 3 || d.RestoredFromRevision != 1 {
		t.Fatalf("dedup %+v %v", d, err)
	}
	if d, err := s.PutSandboxJobDefinition(ctx, account, "ci", second); err != nil || d.Revision != 4 || d.RestoredFromRevision != 0 {
		t.Fatalf("save after rollback %+v %v", d, err)
	}
	if _, err := s.RollbackSandboxJobDefinition(ctx, account, "ci", api.SandboxJobDefinitionRollback{Revision: 2, ExpectedCurrentRevision: 3}); !errors.Is(err, agents.ErrSandboxJobDefinitionConflict) {
		t.Fatalf("ordinary save lost %v", err)
	}
	if d, err := s.RollbackSandboxJobDefinition(ctx, account, "ci", api.SandboxJobDefinitionRollback{Revision: 3, ExpectedCurrentRevision: 4}); err != nil || d.Revision != 5 || d.RestoredFromRevision != 3 || !d.Spec.SamePlan(first) {
		t.Fatalf("nested rollback %+v %v", d, err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO sandbox_job_definitions(account_id,name,revision,spec)
		SELECT account_id,name,$2,spec FROM sandbox_job_definitions WHERE account_id=$1 AND name='ci' AND revision=2`, account, api.SandboxJobDefinitionRevisionsMax); err != nil {
		t.Fatal(err)
	}
	req.ExpectedCurrentRevision = api.SandboxJobDefinitionRevisionsMax
	if _, err := s.RollbackSandboxJobDefinition(ctx, account, "ci", req); !errors.Is(err, agents.ErrSandboxJobDefinitionLimit) {
		t.Fatalf("limit %v", err)
	}
}
