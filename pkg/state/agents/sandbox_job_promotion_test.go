package agents_test

import (
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxJobDefinitionDraftLifecycle(t *testing.T) {
	ctx := t.Context()
	pool := open(t)
	s := agents.New(pool)
	spec := func(cmd string) api.CreateSandboxJobRequest {
		return api.CreateSandboxJobRequest{Command: []string{cmd}}
	}
	if _, err := s.PutSandboxJobDefinitionDraft(ctx, account, "ci", spec("draft")); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("no active plan %v", err)
	}
	if _, err := s.PutSandboxJobDefinition(ctx, account, "ci", spec("active")); err != nil {
		t.Fatal(err)
	}
	d, err := s.PutSandboxJobDefinitionDraft(ctx, account, "ci", spec("draft"))
	if err != nil || !d.Draft || d.Revision != 2 || d.PreviousActiveRevision != 1 {
		t.Fatalf("draft %+v %v", d, err)
	}
	if again, err := s.PutSandboxJobDefinitionDraft(ctx, account, "ci", spec("draft")); err != nil || !again.Draft || again.Revision != 2 {
		t.Fatalf("duplicate draft %+v %v", again, err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO sandbox_job_definitions(account_id,name,revision,spec)
		SELECT account_id,name,revision+1,spec FROM sandbox_job_definitions WHERE account_id=$1 AND name='ci'`, account); err == nil {
		t.Fatal("legacy writer reused draft number")
	}
	if active, err := s.PutSandboxJobDefinition(ctx, account, "ci", spec("active")); err != nil || active.Revision != 1 || active.LatestRevision != 2 || active.Draft {
		t.Fatalf("active dedup %+v %v", active, err)
	}
	if _, err := s.SandboxJobDefinition(ctx, other, "ci", 2); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("foreign draft %v", err)
	}
	if _, err := s.ActivateSandboxJobDefinition(ctx, other, "ci", 2, 1); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("foreign promotion %v", err)
	}
	if _, err := s.ActivateSandboxJobDefinition(ctx, account, "ci", 3, 1); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("missing draft %v", err)
	}
	if list, err := s.ListSandboxJobDefinitions(ctx, account); err != nil || len(list.Items) != 1 || list.Items[0].Revision != 1 || len(list.Drafts) != 1 || list.Drafts[0].Revision != 2 {
		t.Fatalf("list %+v %v", list, err)
	}
	if _, err := s.PutSandboxJobDefinitionDraft(ctx, account, "ci", spec("other-draft")); err != nil {
		t.Fatal(err)
	}
	got, err := s.ActivateSandboxJobDefinition(ctx, account, "ci", 2, 1)
	if err != nil || got.Draft || got.Revision != 2 || got.LatestRevision != 3 || !got.CreatedAt.Equal(d.CreatedAt) || !got.Spec.SamePlan(d.Spec) {
		t.Fatalf("promoted %+v %v", got, err)
	}
	if _, err := s.ActivateSandboxJobDefinition(ctx, account, "ci", 3, 1); !errors.Is(err, agents.ErrSandboxJobDefinitionConflict) {
		t.Fatalf("stale promotion %v", err)
	}
	if got, err := s.SandboxJobDefinition(ctx, account, "ci", 0); err != nil || got.Revision != 2 || got.Draft || got.PreviousActiveRevision != 1 {
		t.Fatalf("active %+v %v", got, err)
	}
	rollback := api.SandboxJobDefinitionRollback{Revision: 1, ExpectedCurrentRevision: 2}
	if got, err := s.RollbackSandboxJobDefinition(ctx, account, "ci", rollback); err != nil || got.Revision != 4 || got.PreviousActiveRevision != 2 || got.RestoredFromRevision != 1 {
		t.Fatalf("rollback %+v %v", got, err)
	}
	if got, err := s.SandboxJobDefinition(ctx, account, "ci", 3); err != nil || !got.Draft || got.Spec.Command[0] != "other-draft" {
		t.Fatalf("superseded pin %+v %v", got, err)
	}
	rollback.Revision, rollback.ExpectedCurrentRevision = 3, 4
	if _, err := s.RollbackSandboxJobDefinition(ctx, account, "ci", rollback); !errors.Is(err, agents.ErrSandboxJobDefinitionConflict) {
		t.Fatalf("rollback to draft %v", err)
	}
	if list, err := s.ListSandboxJobDefinitions(ctx, account); err != nil || len(list.Items) != 1 || list.Items[0].Revision != 4 || len(list.Drafts) != 0 {
		t.Fatalf("superseded list %+v %v", list, err)
	}
	if _, err := s.PutSandboxJobDefinitionDraft(ctx, account, "ci", spec("next")); err != nil {
		t.Fatal(err)
	}
	if got, err := s.PutSandboxJobDefinition(ctx, account, "ci", spec("final")); err != nil || got.Revision != 6 || got.Draft || got.PreviousActiveRevision != 4 {
		t.Fatalf("normal save %+v %v", got, err)
	}
	if _, err := s.ActivateSandboxJobDefinition(ctx, account, "ci", 5, 4); !errors.Is(err, agents.ErrSandboxJobDefinitionConflict) {
		t.Fatalf("lost normal save %v", err)
	}
}

func TestSandboxJobDefinitionDraftNameLimit(t *testing.T) {
	ctx := t.Context()
	pool := open(t)
	s := agents.New(pool)
	spec := api.CreateSandboxJobRequest{Command: []string{"check"}}
	if _, err := pool.Exec(ctx, `INSERT INTO sandbox_job_definitions(account_id,name,revision,spec)
		SELECT $1,'ci-'||n,1,'{"command":["base"]}' FROM generate_series(1,$2::int) n`, account, api.SandboxJobDefinitionNamesMax-1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutSandboxJobDefinitionDraft(ctx, account, "ci-1", spec); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutSandboxJobDefinition(ctx, account, "final", spec); err != nil {
		t.Fatalf("draft consumed a name %v", err)
	}
	if _, err := s.PutSandboxJobDefinition(ctx, account, "overflow", spec); !errors.Is(err, agents.ErrSandboxJobDefinitionLimit) {
		t.Fatalf("name quota %v", err)
	}
}

func TestSandboxJobDefinitionLastDraftSlot(t *testing.T) {
	ctx := t.Context()
	pool := open(t)
	s := agents.New(pool)
	const last = api.SandboxJobDefinitionRevisionsMax
	if _, err := pool.Exec(ctx, `INSERT INTO sandbox_job_definitions(account_id,name,revision,spec) VALUES ($1,'ci',$2,'{"command":["base"]}')`, account, last-1); err != nil {
		t.Fatal(err)
	}
	spec := api.CreateSandboxJobRequest{Command: []string{"trial"}}
	if d, err := s.PutSandboxJobDefinitionDraft(ctx, account, "ci", spec); err != nil || !d.Draft || d.Revision != last {
		t.Fatalf("draft %+v %v", d, err)
	}
	if _, err := s.PutSandboxJobDefinition(ctx, account, "ci", spec); !errors.Is(err, agents.ErrSandboxJobDefinitionLimit) {
		t.Fatalf("draft skipped limit %v", err)
	}
	if d, err := s.ActivateSandboxJobDefinition(ctx, account, "ci", last, last-1); err != nil || d.Draft || d.Revision != last {
		t.Fatalf("final promotion %+v %v", d, err)
	}
}

func TestSandboxJobDefinitionPromotionRace(t *testing.T) {
	ctx := t.Context()
	s := agents.New(open(t))
	if _, err := s.PutSandboxJobDefinition(ctx, account, "ci", api.CreateSandboxJobRequest{Command: []string{"base"}}); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"a", "b"} {
		if _, err := s.PutSandboxJobDefinitionDraft(ctx, account, "ci", api.CreateSandboxJobRequest{Command: []string{cmd}}); err != nil {
			t.Fatal(err)
		}
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, revision := range []int{2, 3} {
		go func() {
			<-start
			_, err := s.ActivateSandboxJobDefinition(ctx, account, "ci", revision, 1)
			results <- err
		}()
	}
	close(start)
	wins, conflicts := 0, 0
	for range 2 {
		err := <-results
		switch {
		case err == nil:
			wins++
		case errors.Is(err, agents.ErrSandboxJobDefinitionConflict):
			conflicts++
		default:
			t.Fatal(err)
		}
	}
	if wins != 1 || conflicts != 1 {
		t.Fatalf("wins %d conflicts %d", wins, conflicts)
	}
}
