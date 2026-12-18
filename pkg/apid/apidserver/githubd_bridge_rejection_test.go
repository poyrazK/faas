package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
	"github.com/onebox-faas/faas/pkg/state"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// activityBridgeStore adds the org activity capability to the bridge stub.
type activityBridgeStore struct {
	*bridgeStubStore
	personalOrg string
	activity    []state.OrgActivity
}

func (s *activityBridgeStore) AppendOrgActivity(_ context.Context, entry state.OrgActivity) (state.OrgActivity, error) {
	s.activity = append(s.activity, entry)
	return entry, nil
}

func (s *activityBridgeStore) ListOrgActivity(context.Context, state.OrgActivityFilter) ([]state.OrgActivity, error) {
	return s.activity, nil
}

func (s *activityBridgeStore) OrgByPersonalAccount(context.Context, string) (state.Org, error) {
	if s.personalOrg == "" {
		return state.Org{}, errors.New("no personal organization in this fixture")
	}
	return state.Org{ID: s.personalOrg}, nil
}

// A push the secret scan refuses creates no deployment, so it is recorded as
// org activity naming the finding; otherwise the dashboard never shows it.
// The hint names the allow marker for a deliberate test fixture.
func TestEnqueueBuild_RecordsSourceRejectionActivity(t *testing.T) {
	const (
		accountID = "acct-1"
		appID     = "0193b6a0-0000-7000-8000-000000000001"
		orgID     = "0193b6a0-0000-7000-8000-0000000000aa"
	)
	store := &activityBridgeStore{personalOrg: orgID, bridgeStubStore: &bridgeStubStore{app: state.App{
		ID: appID, AccountID: accountID, Slug: "navada", Status: state.AppActive}}}
	bridge := newBridge(t, store, &bridgeStubNotifier{})
	path, size := stageFixtureFile(t, bridge.stagingRoot, filepath.Join(accountID, appID, "abc123"),
		[]byte("const key = `-----BEGIN RSA PRIVATE KEY-----`;\n"))
	req := &githubdpb.EnqueueBuildRequest{
		AccountId: accountID, AppId: appID, CommitSha: "abc123", SourcePath: path,
		SourceUrl: "https://codeload.example.com/repo/tar.gz/abc123", SourceBytes: size,
		RepoFullName: "octo/navada", Branch: "main", Pusher: "octocat", DeploymentScope: "production",
	}

	_, err := bridge.EnqueueBuild(t.Context(), req)
	if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "secret scan: ") {
		t.Fatalf("EnqueueBuild err = %v, want the secret scan refusal", err)
	}
	if !strings.Contains(err.Error(), "gregale:allow-secret") {
		t.Fatalf("EnqueueBuild err = %v, want the hint to name the allow marker", err)
	}
	if store.createDeploymentReturned.ID != "" {
		t.Fatalf("refused push created deployment %q", store.createDeploymentReturned.ID)
	}
	if len(store.activity) != 1 {
		t.Fatalf("activity = %+v, want one rejected-deploy entry", store.activity)
	}
	got := store.activity[0]
	if got.Kind != "deploy.rejected" || got.SourceType != "deployment.rejected" || got.SourceID != appID+":production@abc123" ||
		got.OrgID.String() != orgID || got.ResourceLabel != "navada" || got.DeploymentID != nil {
		t.Fatalf("activity = %+v, want deploy.rejected for navada@abc123", got)
	}
	var data map[string]string
	if err := json.Unmarshal(got.Data, &data); err != nil {
		t.Fatalf("activity data: %v", err)
	}
	if !strings.HasPrefix(data["reason"], "secret scan: ") || !strings.Contains(data["reason"], "index.js:1 (private_key_block)") ||
		data["commit"] != "abc123" || data["repo"] != "octo/navada" || data["branch"] != "main" || data["scope"] != "production" {
		t.Fatalf("activity data = %v, want the finding, commit, repo, branch and scope", data)
	}
	if summary := orgActivitySummary(got); !strings.HasPrefix(summary, "navada was not deployed from GitHub Actions: secret scan: ") {
		t.Fatalf("summary = %q", summary)
	}

	// A redelivery of the same push records under the same source id.
	if _, err := bridge.EnqueueBuild(t.Context(), req); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("second EnqueueBuild err = %v", err)
	}
	if len(store.activity) != 2 || store.activity[1].SourceID != got.SourceID {
		t.Fatalf("redelivery activity = %+v, want the same source id (the store's unique key drops it)", store.activity)
	}
}

// A PR preview's refusal reports through its preview set, check and comment,
// not the org activity feed; an environment branch build is a push and does.
func TestRecordSourceRejection_SkipsPreviews(t *testing.T) {
	const orgID = "0193b6a0-0000-7000-8000-0000000000aa"
	app := state.App{ID: "0193b6a0-0000-7000-8000-000000000002", AccountID: "acct-1", Slug: "pr-61-navada", Status: state.AppActive}
	refusal := status.Error(codes.InvalidArgument, "EnqueueBuild: secret scan: Secret-shaped values found in uploaded source: a.rs:1 (private_key_block)")
	for _, tc := range []struct {
		name string
		req  *githubdpb.EnqueueBuildRequest
		want int
	}{
		{name: "preview", req: &githubdpb.EnqueueBuildRequest{CommitSha: "abc", EventKind: githubdpb.EnqueueBuildEventKind_EVENT_KIND_PULL_REQUEST}},
		{name: "environment branch", want: 1, req: &githubdpb.EnqueueBuildRequest{CommitSha: "abc",
			EventKind: githubdpb.EnqueueBuildEventKind_EVENT_KIND_PULL_REQUEST, EnvironmentBranch: true}},
		{name: "push", want: 1, req: &githubdpb.EnqueueBuildRequest{CommitSha: "abc", EventKind: githubdpb.EnqueueBuildEventKind_EVENT_KIND_PUSH}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &activityBridgeStore{personalOrg: orgID, bridgeStubStore: &bridgeStubStore{app: app}}
			bridge := newBridge(t, store, &bridgeStubNotifier{})
			bridge.recordSourceRejection(t.Context(), state.Account{ID: "acct-1"}, app, tc.req, refusal)
			if len(store.activity) != tc.want {
				t.Fatalf("activity = %+v, want %d entries", store.activity, tc.want)
			}
		})
	}
}
