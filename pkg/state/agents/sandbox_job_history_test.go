package agents_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxJobHistoryScopesFiltersAndPages(t *testing.T) {
	pool := open(t)
	ctx := t.Context()
	raw, err := migrations.FS.ReadFile("20261206161800100_sandbox_job_history_index.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := pgtest.ExecMigration(ctx, t, pool, string(raw), true); err != nil {
		t.Fatal(err)
	}
	store := agents.New(pool)
	now := time.Now().UTC().Truncate(time.Microsecond)
	commit := strings.Repeat("a", 40)
	create := func(owner, repo, key, status, parent string) agents.SandboxJob {
		t.Helper()
		ref := "main"
		if parent != "" {
			ref = commit
		}
		job, err := store.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{AccountID: owner}),
			key, agents.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{
				SandboxCheckoutRequest: api.SandboxCheckoutRequest{Repository: repo, Ref: ref},
				Command:                []string{"test-command"}, Artifact: "reports",
			}, RerunOf: parent}, now.Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		progress, err := json.Marshal(agents.SandboxJobProgress{
			TimeoutSeconds: 90, Checkout: &api.SandboxCheckout{Repository: repo, Ref: "main", CommitSHA: commit},
			Logs: api.SandboxJobLogs{Stdout: []byte(strings.Repeat("kept only in logs\n", 500)), Truncated: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE sandbox_jobs SET state=$2, progress=$3, created_at=$4 WHERE id=$1`,
			job.ID, status, progress, now); err != nil {
			t.Fatal(err)
		}
		return job
	}
	a := create(account, "Acme/API", "first", api.SandboxJobFailed, "")
	b := create(account, "acme/api", "second", api.SandboxJobFailed, a.ID)
	replay := b.Request
	replay.TimeoutSeconds = 90
	retried, err := store.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{}), "second", replay, now.Add(time.Hour))
	if err != nil || retried.ID != b.ID || retried.Request.TimeoutSeconds != b.Request.TimeoutSeconds {
		t.Fatalf("rerun after a newer source checkpoint = %+v, %v", retried, err)
	}
	create(account, "acme/api", "success", api.SandboxJobSucceeded, "")
	create(account, "acme/other", "other-repo", api.SandboxJobFailed, "")
	foreign := create(other, "acme/api", "foreign", api.SandboxJobFailed, "")

	// Both matching jobs have the same creation time, so UUID order breaks ties.
	firstID, secondID := a.ID, b.ID
	if secondID > firstID {
		firstID, secondID = secondID, firstID
	}
	params := api.SandboxJobListParams{Repository: "ACME/api", State: api.SandboxJobFailed, Limit: 1}
	page, err := store.ListSandboxJobs(ctx, account, params)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != firstID || page.NextBefore != firstID {
		t.Fatalf("first page %+v, %v", page, err)
	}
	params.Before = page.NextBefore
	next, err := store.ListSandboxJobs(ctx, account, params)
	if err != nil || len(next.Items) != 1 || next.Items[0].ID != secondID || next.NextBefore != "" {
		t.Fatalf("second page %+v, %v", next, err)
	}
	for _, view := range []api.SandboxJob{page.Items[0], next.Items[0]} {
		if view.Checkout == nil || view.Checkout.CommitSHA != commit || !view.LogsTruncated || view.TimeoutSeconds != 90 ||
			view.ID == b.ID && view.RerunOf != a.ID {
			t.Fatalf("history receipt %+v", view)
		}
	}
	params.Before = foreign.ID
	foreignPage, err := store.ListSandboxJobs(ctx, account, params)
	if err != nil || len(foreignPage.Items) != 0 {
		t.Fatalf("foreign cursor leaked into history %+v, %v", foreignPage, err)
	}
	all, err := store.ListSandboxJobs(ctx, account, api.SandboxJobListParams{})
	if err != nil || len(all.Items) != 4 || all.NextBefore != "" {
		t.Fatalf("unfiltered history %+v, %v", all, err)
	}
}
