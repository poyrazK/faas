// adr: 20261223120000
package agents_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func devRun(t *testing.T, s *agents.Store, prompt string, source *agents.RunSource) (agents.Run, error) {
	t.Helper()
	return s.AdmitDevRun(context.Background(), agents.Admission{AccountID: account, Agent: "triage", Trigger: api.AgentRunTriggerDev,
		Limits: roomy, Source: source}, agents.DeployTarget{AccountID: account, Scope: "default"}, declared(prompt)[0])
}

// §7 — a dev run neither needs nor changes the deployed agent, and nothing
// but another dev run can reach its version.
func TestDevRunLeavesTheAgentAlone(t *testing.T) {
	pool, s := deployFixture(t)
	ctx := context.Background()
	first, err := devRun(t, s, "draft one", nil)
	if err != nil || first.AgentName != "triage" || first.AgentVersion != 1 || first.Trigger != api.AgentRunTriggerDev {
		t.Fatalf("dev run of an undeployed agent: %+v %v", first, err)
	}
	if _, _, err := s.Agent(ctx, account, "triage"); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("the dev agent is readable: %v", err)
	}
	if list, err := s.Agents(ctx, account, "", 10); err != nil || len(list) != 0 {
		t.Fatalf("the dev agent is listed: %+v %v", list, err)
	}

	if v := resolve(t, s, shopApp, "released"); v != 1 {
		t.Fatalf("the deploy after a dev run got version %d", v)
	}
	deployment(t, pool, `{"triage":1}`, "live", "complete", 100)
	second, err := devRun(t, s, "draft two", nil)
	if err != nil || second.AgentID != first.AgentID || second.AgentVersion != 2 {
		t.Fatalf("second draft: %+v %v", second, err)
	}
	again, err := devRun(t, s, "draft one", nil)
	if err != nil || again.AgentVersion != 1 {
		t.Fatalf("an unchanged draft made version %d %v", again.AgentVersion, err)
	}
	live := admit(t, s, agents.Admission{})
	if live.AgentID == first.AgentID || live.AgentVersion != 1 {
		t.Fatalf("the released agent ran a draft: %+v", live)
	}
	if _, _, err := s.AdmitRun(ctx, agents.Admission{AccountID: account, Agent: "triage", Version: 2, Trigger: "api", Limits: roomy}); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("a run named a draft's version: %v", err)
	}
}

// §7 — buckets are those of the app that manages the agent.
func TestDevRunBuckets(t *testing.T) {
	pool, s := deployFixture(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO object_buckets (id, account_id, app_id, name, scope) VALUES (gen_random_uuid(),$1,$2,'reports','default')`, account, shopApp); err != nil {
		t.Fatal(err)
	}
	draft := declared("one")[0]
	draft.Spec.Deliveries = []agents.Delivery{{Type: api.AgentDeliveryBucket, Bucket: "reports", Prefix: "runs/"}}
	run := func() error {
		_, err := s.AdmitDevRun(ctx, agents.Admission{AccountID: account, Agent: "triage", Trigger: api.AgentRunTriggerDev, Limits: roomy},
			agents.DeployTarget{AccountID: account, Scope: "default"}, draft)
		return err
	}
	var ref *agents.ReferenceError
	if err := run(); !errors.As(err, &ref) || ref.Kind != agents.ReferenceBucket {
		t.Fatalf("no app to look the bucket up in: %v", err)
	}
	resolve(t, s, shopApp, "released")
	if err := run(); err != nil {
		t.Fatalf("the managing app's bucket: %v", err)
	}
}

// §7 — working files are usable once stored, kept while a run needs them,
// and removed after their retention.
func TestDevSourceLifecycle(t *testing.T) {
	pool, s := deployFixture(t)
	ctx := context.Background()
	kept := agents.RunSource{SHA256: strings.Repeat("a", 64), Bytes: 100}
	old := agents.RunSource{SHA256: strings.Repeat("b", 64), Bytes: 50}
	var removed []string
	remove := func(_ context.Context, _, digest string) error { removed = append(removed, digest); return nil }

	if _, err := devRun(t, s, "one", &kept); !errors.Is(err, agents.ErrDevSourceMissing) {
		t.Fatalf("files never uploaded: %v", err)
	}
	for _, source := range []agents.RunSource{kept, old} {
		if ready, err := s.ReserveDevSource(ctx, account, source, 150); err != nil || ready {
			t.Fatalf("reserve: %t %v", ready, err)
		}
	}
	if _, err := devRun(t, s, "one", &kept); !errors.Is(err, agents.ErrDevSourceMissing) {
		t.Fatalf("files still uploading: %v", err)
	}
	for _, source := range []agents.RunSource{kept, old} {
		if err := s.CompleteDevSource(ctx, account, source.SHA256); err != nil {
			t.Fatal(err)
		}
	}
	if ready, err := s.ReserveDevSource(ctx, account, kept, 150); err != nil || !ready {
		t.Fatalf("a second upload of stored files: %t %v", ready, err)
	}
	var limit *agents.LimitError
	if _, err := s.ReserveDevSource(ctx, account, agents.RunSource{SHA256: strings.Repeat("c", 64), Bytes: 1}, 150); !errors.As(err, &limit) || limit.Limit != "AgentDevSourceBytesPerAccount" {
		t.Fatalf("over the limit: %v", err)
	}

	run, err := devRun(t, s, "one", &agents.RunSource{SHA256: kept.SHA256})
	if err != nil {
		t.Fatal(err)
	}
	var digest string
	var size int64
	if err := pool.QueryRow(ctx, `SELECT source_sha256, source_bytes FROM agent_runs WHERE id=$1`, run.ID).Scan(&digest, &size); err != nil || digest != kept.SHA256 || size != kept.Bytes {
		t.Fatalf("the run's files: %s %d %v", digest, size, err)
	}
	if n, err := s.SweepDevSources(ctx, "", time.Now().Add(-time.Hour), 10, remove); err != nil || n != 0 {
		t.Fatalf("swept files in retention: %d %v", n, err)
	}
	failing := func(context.Context, string, string) error { return errors.New("storage is down") }
	if _, err := s.SweepDevSources(ctx, "", time.Now().Add(time.Hour), 10, failing); err == nil {
		t.Fatal("a failed removal was reported as done")
	}
	if n, err := s.SweepDevSources(ctx, other, time.Now().Add(time.Hour), 10, remove); err != nil || n != 0 {
		t.Fatalf("swept another account's files: %d %v", n, err)
	}
	if n, err := s.SweepDevSources(ctx, account, time.Now().Add(time.Hour), 10, remove); err != nil || n != 1 || !slices.Equal(removed, []string{old.SHA256}) {
		t.Fatalf("swept %d %v %v; the unfinished run needs the other archive", n, removed, err)
	}
	if _, err := s.CancelRun(ctx, account, run.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := s.SweepDevSources(ctx, "", time.Now().Add(time.Hour), 10, remove); err != nil || n != 1 {
		t.Fatalf("after the run: %d %v", n, err)
	}
}
