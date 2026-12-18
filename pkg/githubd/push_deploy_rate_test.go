// adr: 20261105095300
package githubd

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

// A push whose services do not all fit the hourly deploy budget deploys none
// of them, so the project never lands on mixed releases.
func TestPushOverDeployRateDeploysNoService(t *testing.T) {
	scan := reposcan.Result{Tier: reposcan.TierCompose, Workloads: []reposcan.Workload{
		{Class: reposcan.ClassHTTP, Name: "api", RootDir: "services/auth/api", DetectedBy: reposcan.Detection{Detector: "compose"}},
		{Class: reposcan.ClassHTTP, Name: "billing", RootDir: "services/billing", DetectedBy: reposcan.Detection{Detector: "compose"}},
	}}
	rig, svc, rec, checks := pushRig(t, &scan, nil)
	ctx := context.Background()
	limit := api.PlanHobby.DeploysPerHour()
	for range limit - 1 {
		if _, err := rig.mem.ConsumeAccountDeployRate(ctx, rig.acct, limit, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
	}
	push(t, svc, "c0ffee01")
	if len(rec.calls) != 0 {
		t.Fatalf("push deployed %d of 2 services with 1 deploy left: %+v", len(rec.calls), rec.calls)
	}
	apps, err := rig.mem.AppsForProject(ctx, rig.acct, mustProjectID(t, rig))
	if err != nil || len(apps) != 2 {
		t.Fatalf("apps = %d, %v", len(apps), err)
	}
	for _, app := range apps {
		if !failedCheck(*checks, app.Slug, "needs 2 deploys") {
			t.Fatalf("no deploy-rate check for %s: %+v", app.Slug, *checks)
		}
	}
}

// A push that fits the budget deploys every service.
func TestPushWithinDeployRateDeploysEveryService(t *testing.T) {
	scan := reposcan.Result{Tier: reposcan.TierCompose, Workloads: []reposcan.Workload{
		{Class: reposcan.ClassHTTP, Name: "api", RootDir: "services/auth/api", DetectedBy: reposcan.Detection{Detector: "compose"}},
		{Class: reposcan.ClassHTTP, Name: "billing", RootDir: "services/billing", DetectedBy: reposcan.Detection{Detector: "compose"}},
	}}
	rig, svc, rec, _ := pushRig(t, &scan, nil)
	limit := api.PlanHobby.DeploysPerHour()
	for range limit - 2 {
		if _, err := rig.mem.ConsumeAccountDeployRate(context.Background(), rig.acct, limit, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
	}
	push(t, svc, "c0ffee01")
	if len(rec.calls) != 2 {
		t.Fatalf("push deployed %d of 2 services with 2 deploys left: %+v", len(rec.calls), rec.calls)
	}
}

type quotaRetryStore struct {
	*scriptedDeliveryStore
	delay time.Duration
}

func (s *quotaRetryStore) DeferDelivery(_ context.Context, _ WebhookDelivery, delay time.Duration) error {
	s.delay = delay
	return nil
}

func TestPushRetryResumesPartialProjectAtQuota(t *testing.T) {
	t.Run("one slot remains", func(t *testing.T) { testPartialPushAtQuota(t, false) })
	t.Run("another deploy takes last slot", func(t *testing.T) { testPartialPushAtQuota(t, true) })
}

func testPartialPushAtQuota(t *testing.T, exhaust bool) {
	scan := reposcan.Result{Tier: reposcan.TierCompose, Workloads: []reposcan.Workload{
		{Class: reposcan.ClassHTTP, Name: "api", RootDir: "services/auth/api", DetectedBy: reposcan.Detection{Detector: "compose"}},
		{Class: reposcan.ClassHTTP, Name: "billing", RootDir: "services/billing", DetectedBy: reposcan.Detection{Detector: "compose"}},
	}}
	rig, svc, _, checks := pushRig(t, &scan, nil)
	ctx := context.WithValue(t.Context(), webhookDeliveryContextKey{}, "partial-push")
	limit, now := api.PlanHobby.DeploysPerHour(), time.Now().UTC()
	if _, err := rig.mem.ReserveAccountDeployRate(ctx, rig.acct, limit, limit-2, now); err != nil {
		t.Fatal(err)
	}
	calls := 0
	interrupted := errors.New("bridge unavailable")
	svc.Enqueuer = configurationRetryEnqueuer(func(ctx context.Context, spec BuildSpec) (state.Build, error) {
		calls++
		if calls == 2 {
			return state.Build{}, interrupted
		}
		id, build := state.GitHubDeliveryIDs(spec.DeliveryID, spec.App.ID)
		if existing, err := rig.mem.BuildByID(ctx, build); !errors.Is(err, state.ErrNotFound) {
			return existing, err
		}
		claim, err := rig.mem.BeginDelivery(ctx, id, build, &state.DeliveryRate{AccountID: rig.acct, Limit: limit, Now: now})
		var rate *state.DeliveryRateLimitError
		if errors.As(err, &rate) {
			return state.Build{}, githubdgrpc.DeliveryRateLimited(rate.Error(), rate.Snapshot.WindowResetsAt.Sub(now))
		}
		if err != nil {
			return state.Build{}, err
		}
		_, err = rig.mem.CreateDeployment(claim.Context(ctx), state.Deployment{
			ID: id, AppID: spec.App.ID, Kind: state.DeploymentKindGitHub, Status: state.DeployPending, CommitSHA: spec.CommitSHA,
		})
		if err != nil {
			return state.Build{}, err
		}
		return rig.mem.CreateBuildWithID(ctx, build, id, state.DeploymentKindGitHub, 1, "")
	})
	body := []byte(`{"ref":"refs/heads/main","after":"c0ffee01","installation":{"id":42},"repository":{"full_name":"octo/api","name":"api"},"pusher":{"name":"alice"}}`)
	first, err := svc.HandlePushRequest(ctx, body)
	if !errors.Is(err, interrupted) || len(first.BuildIDs) != 1 {
		t.Fatalf("partial push=%+v, err=%v", first, err)
	}
	wantRemaining := 0
	if exhaust {
		if _, err := rig.mem.ConsumeAccountDeployRate(ctx, rig.acct, limit, now); err != nil {
			t.Fatal(err)
		}
		workerCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		delivery := WebhookDelivery{DeliveryID: "partial-push", EventType: "push", Payload: body, Attempts: webhookMaxAttempts}
		inbox := &quotaRetryStore{scriptedDeliveryStore: &scriptedDeliveryStore{
			queue: []WebhookDelivery{delivery}, cancel: cancel, failed: make(map[string]bool),
		}}
		RunWebhookDeliveryWorker(workerCtx, inbox, svc, svc.Log)
		if inbox.delay != state.AccountDeployRateWindow || len(inbox.failed)+len(inbox.completed) != 0 {
			t.Fatalf("last retry: delay=%v failed=%v completed=%v", inbox.delay, inbox.failed, inbox.completed)
		}
		now = now.Add(inbox.delay)
		wantRemaining = limit - 1
	}
	for range 2 {
		retry, err := svc.HandlePushRequest(ctx, body)
		if err != nil || len(retry.BuildIDs) != 2 || retry.BuildIDs[0] != first.BuildIDs[0] || len(*checks) != 0 {
			t.Fatalf("retry=%+v, err=%v, checks=%+v", retry, err, *checks)
		}
	}
	if rate, err := rig.mem.ReadAccountDeployRate(ctx, rig.acct, limit, now); err != nil || rate.Remaining != wantRemaining {
		t.Fatalf("rate=%+v, err=%v", rate, err)
	}
}
