package githubd

import (
	"context"
	"encoding/json"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type configurationRetryEnqueuer func(context.Context, BuildSpec) (state.Build, error)

func (f configurationRetryEnqueuer) Enqueue(ctx context.Context, spec BuildSpec) (state.Build, error) {
	return f(ctx, spec)
}

func TestGitHubWorkerRetriesRecordedPreviewConfiguration(t *testing.T) {
	ctx := t.Context()
	rig := newPreviewRig(t)
	svc, rec := newPreviewService(t, rig)
	svc.Source = &stubSource{fsys: fstest.MapFS{"Dockerfile": &fstest.MapFile{Data: []byte("FROM scratch\n")}}}
	svc.WorkDir = t.TempDir()
	svc.Reconcile.Scan = func(fs.FS, reposcan.ScanOptions) (reposcan.Result, error) {
		return reposcan.Result{Workloads: []reposcan.Workload{{Name: "api", Dockerfile: "Dockerfile"}}}, nil
	}
	head := strings.Repeat("a", 40)
	current := PullRequestSnapshot{State: "open", HeadSHA: head, HeadRepoFullName: "octo/api"}
	svc.PullRequests = stubCurrentPullRequests{snapshot: current}
	var blocked state.App
	var accepted int
	svc.Enqueuer = configurationRetryEnqueuer(func(ctx context.Context, spec BuildSpec) (state.Build, error) {
		if spec.CommitSHA != head {
			t.Fatalf("enqueued another head: %s", spec.CommitSHA)
		}
		if blocked.ID != "" {
			accepted++
			if spec.App.ID != blocked.ID || !strings.HasPrefix(spec.DeliveryID, "preview-configuration:") {
				t.Fatalf("retry changed preview identity: %+v", spec)
			}
			return state.Build{ID: "accepted-build"}, nil
		}
		blocked = spec.App
		env, err := rig.mem.PRPreviewEnvironmentByRoot(ctx, blocked.ID)
		if err != nil {
			return state.Build{}, err
		}
		config := state.PRPreviewConfiguration{ParentAppID: rig.parentID, DeliveryID: spec.DeliveryID,
			Report: api.PreviewConfigurationReport{CommitSHA: head, Scope: api.PreviewEnvScope, Status: api.SourceConfigurationBlocked}}
		if err := rig.mem.RecordPRPreviewConfiguration(ctx, rig.acct, env.Set, config, "API_TOKEN missing."); err != nil {
			return state.Build{}, err
		}
		refused, err := status.New(codes.FailedPrecondition, "API_TOKEN missing. Set a test secret in pr-preview.").WithDetails(
			&errdetails.ErrorInfo{Domain: "gregale.dev", Reason: "PR_PREVIEW_CONFIGURATION", Metadata: map[string]string{"status": "blocked"}})
		if err != nil {
			return state.Build{}, err
		}
		return state.Build{}, refused.Err()
	})
	event := pullRequestOpenedBody(42, head)
	if err := svc.HandleWebhookDelivery(ctx, WebhookDelivery{DeliveryID: "original", EventType: "pull_request", Payload: event}); !IsIgnored(err) ||
		!strings.Contains(failedPreviewSummary(rec), "API_TOKEN missing") || accepted != 0 {
		t.Fatalf("configuration failure went unreported: %v, %q, accepted=%d", err, failedPreviewSummary(rec), accepted)
	}
	payload, err := json.Marshal(state.PRPreviewConfigurationRetry{AccountID: rig.acct, ParentAppID: rig.parentID,
		RootAppID: blocked.ID, CommitSHA: head, Event: event})
	if err != nil {
		t.Fatal(err)
	}
	retry := WebhookDelivery{DeliveryID: "preview-configuration:" + blocked.ID + ":" + head, EventType: api.PreviewConfigurationRetryEvent, Payload: payload}
	newHead := current
	newHead.HeadSHA = strings.Repeat("b", 40)
	svc.PullRequests = stubCurrentPullRequests{snapshot: newHead}
	if err := svc.HandleWebhookDelivery(ctx, retry); !IsIgnored(err) || accepted != 0 {
		t.Fatalf("stale retry reached the build queue: %v, accepted=%d", err, accepted)
	}
	svc.PullRequests = stubCurrentPullRequests{snapshot: current}
	branches := &fakePullRequestBranches{}
	svc.PullRequestBranches = branches
	if err := svc.HandleWebhookDelivery(ctx, retry); err != nil || accepted != 1 || len(branches.ensured) != 0 {
		t.Fatalf("same-head retry = %v, accepted=%d, branch calls=%d", err, accepted, len(branches.ensured))
	}
}
