package agents_test

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxJobDefinitionProtection(t *testing.T) {
	ctx := t.Context()
	pool := open(t)
	s := agents.New(pool)
	spec := api.CreateSandboxJobRequest{Command: []string{"active"}}
	next := api.CreateSandboxJobRequest{Command: []string{"draft"}}
	p := api.SandboxJobDefinitionProtection{RequireDraft: true}
	if err := s.SetSandboxJobDefinitionProtection(ctx, account, "ci", &p); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("missing name %v", err)
	}
	active, err := s.PutSandboxJobDefinition(ctx, account, "ci", spec)
	if err != nil {
		t.Fatal(err)
	}
	read := func() agents.SandboxJobProtection {
		t.Helper()
		got, err := s.SandboxJobDefinitionProtection(ctx, account, "ci")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	write := func(policy *api.SandboxJobDefinitionProtection) {
		t.Helper()
		if err := s.SetSandboxJobDefinitionProtection(ctx, account, "ci", policy); err != nil {
			t.Fatal(err)
		}
	}
	if got := read(); got.Version != "" || got.Policy.RequireDraft {
		t.Fatalf("initial %+v", got)
	}
	write(&p)
	first := read()
	write(&p)
	if first.Version == "" || !first.Policy.RequireDraft || read().Version != first.Version {
		t.Fatal("identical PUT changed policy version")
	}
	if _, err := s.SandboxJobDefinitionProtection(ctx, other, "ci"); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("foreign read %v", err)
	}
	if err := s.SetSandboxJobDefinitionProtection(ctx, other, "ci", nil); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("foreign delete %v", err)
	}
	if _, err := s.PutSandboxJobDefinition(ctx, other, "ci", spec); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutSandboxJobDefinition(ctx, other, "ci", next); err != nil {
		t.Fatalf("protection crossed accounts %v", err)
	}
	if d, err := s.PutSandboxJobDefinition(ctx, account, "ci", spec); err != nil || d.Revision != 1 {
		t.Fatalf("unchanged %+v %v", d, err)
	}
	if _, err := s.PutSandboxJobDefinition(ctx, account, "ci", next); !errors.Is(err, agents.ErrSandboxJobDefinitionProtected) {
		t.Fatalf("direct publish %v", err)
	}
	// During an upgrade an older writer would omit protection_version.
	_, err = pool.Exec(ctx, `INSERT INTO sandbox_job_definitions(account_id,name,revision,spec)
		SELECT account_id,name,revision+1,spec FROM sandbox_job_definitions WHERE account_id=$1 AND name='ci'`, account)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
		t.Fatalf("legacy publication %v", err)
	}
	d, err := s.PutSandboxJobDefinitionDraft(ctx, account, "ci", next)
	if err != nil || !d.Draft || d.Revision != 2 {
		t.Fatalf("draft %+v %v", d, err)
	}
	if _, err := s.ActivateSandboxJobDefinition(ctx, account, "ci", 2, 1); !errors.Is(err, agents.ErrSandboxJobDefinitionConflict) {
		t.Fatalf("unchecked activation %v", err)
	}
	ten := 10
	p.RequirePassingGate = true
	p.MaxRuntimeGrowthPercent = &ten
	write(&p)
	version := read().Version
	if _, err := s.ActivateCheckedSandboxJobDefinition(ctx, account, "ci", 2, 1, first.Version, nil); !errors.Is(err, agents.ErrSandboxJobDefinitionConflict) {
		t.Fatalf("stale policy %v", err)
	}
	observed := 0.0
	gate := api.SandboxJobDefinitionGateResult{
		Mode: "fail", Outcome: "passed", ComparisonMode: "strict", MinRuns: 5, ComparablePairs: 5,
		Current:  api.SandboxJobRevisionSummary{Definition: d.SandboxJobDefinitionRef},
		Baseline: &api.SandboxJobRevisionSummary{Definition: active.SandboxJobDefinitionRef},
		Checks:   []api.SandboxJobDefinitionGateCheck{{Metric: "median_command_ms", Outcome: "passed", Limit: 10, Observed: &observed}},
	}
	reject := func(g *api.SandboxJobDefinitionGateResult) {
		t.Helper()
		if _, err := s.ActivateCheckedSandboxJobDefinition(ctx, account, "ci", 2, 1, version, g); !errors.Is(err, agents.ErrSandboxJobDefinitionProtected) {
			t.Fatalf("accepted invalid evidence %+v, error %v", g, err)
		}
	}
	reject(nil)
	for _, change := range []func(*api.SandboxJobDefinitionGateResult){
		func(g *api.SandboxJobDefinitionGateResult) { g.Outcome = "failed" },
		func(g *api.SandboxJobDefinitionGateResult) { g.Current.Definition.Revision = 3 },
		func(g *api.SandboxJobDefinitionGateResult) { g.ComparisonMode = "matched" },
		func(g *api.SandboxJobDefinitionGateResult) { g.ComparablePairs = 4 },
		func(g *api.SandboxJobDefinitionGateResult) { g.MinRuns = 4 },
		func(g *api.SandboxJobDefinitionGateResult) { g.Checks = nil },
		func(g *api.SandboxJobDefinitionGateResult) { g.Checks[0].Limit = 11 },
	} {
		bad := gate
		bad.Checks = append([]api.SandboxJobDefinitionGateCheck(nil), gate.Checks...)
		change(&bad)
		reject(&bad)
	}
	write(nil)
	write(&p)
	if _, err := s.ActivateCheckedSandboxJobDefinition(ctx, account, "ci", 2, 1, version, &gate); !errors.Is(err, agents.ErrSandboxJobDefinitionConflict) {
		t.Fatalf("recreated policy accepted stale gate %v", err)
	}
	version = read().Version
	if got, err := s.ActivateCheckedSandboxJobDefinition(ctx, account, "ci", 2, 1, version, &gate); err != nil || got.Draft || got.Revision != 2 {
		t.Fatalf("promotion %+v %v", got, err)
	}
	r, err := s.RollbackSandboxJobDefinition(ctx, account, "ci", api.SandboxJobDefinitionRollback{Revision: 1, ExpectedCurrentRevision: 2})
	if err != nil || r.RestoredFromRevision != 1 || r.Revision != 3 || read().Version != version {
		t.Fatalf("protected rollback %+v %v", r, err)
	}
	var published int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM sandbox_job_definitions WHERE account_id=$1 AND name='ci' AND protection_version::text=$2`, account, version).Scan(&published); err != nil || published != 2 {
		t.Fatalf("policy receipts %d %v", published, err)
	}
	write(nil)
	if got, err := s.PutSandboxJobDefinition(ctx, account, "ci", next); err != nil || got.Revision != 4 {
		t.Fatalf("unprotected %+v %v", got, err)
	}
}
