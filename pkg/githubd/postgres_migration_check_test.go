package githubd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

type changingMigrationPR struct {
	state    githubdgrpc.CIPullRequest
	baseHead string
}

func (p *changingMigrationPR) CIPullRequest(context.Context, int64, string, int64) (githubdgrpc.CIPullRequest, error) {
	return p.state, nil
}

func (p *changingMigrationPR) BranchHead(context.Context, int64, string, string) (string, error) {
	return p.baseHead, nil
}

func TestPostgresMigrationCheckUpdatesSameHeadAndRejectsOldBase(t *testing.T) {
	const binding = "3226f622-5923-4b47-b5f6-b1a645274070"
	const run = "baa2b114-8a85-4dbd-89d5-01ce8a6d4de5"
	installs := newMemStoreInstalls()
	if err := installs.Upsert(t.Context(), state.GitHubInstall{AccountID: "owner", InstallationID: 41, AuditGithubLogin: "owner"}); err != nil {
		t.Fatal(err)
	}
	live, _ := decodeCIPullRequest([]byte(ciPullRequestJSON()), 42)
	provider := &changingMigrationPR{state: live, baseHead: live.BaseSHA}
	var remote checkRunRequest
	writer := executionCICheckWriter(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			if remote.Name == "" {
				_, _ = w.Write([]byte(`{"check_runs":[]}`))
				return
			}
			// A different GitHub App cannot claim this Check Run identity.
			_, _ = fmt.Fprintf(w, `{"check_runs":[{"id":98,"name":%q,"head_sha":%q,"external_id":%q,"app":{"id":2}},{"id":99,"name":%q,"head_sha":%q,"external_id":%q,"app":{"id":7}}]}`,
				remote.Name, live.HeadSHA, remote.ExternalID, remote.Name, live.HeadSHA, remote.ExternalID)
			return
		}
		var update checkRunRequest
		if err := json.NewDecoder(r.Body).Decode(&update); err != nil {
			t.Error(err)
		}
		if remote.Name == "" {
			if r.Method != http.MethodPost || update.HeadSHA != live.HeadSHA || update.Conclusion != "success" || !strings.HasSuffix(update.DetailsURL, "/postgres/rehearsals/"+run) {
				t.Errorf("first check: %s %+v", r.Method, update)
			}
		} else if r.Method != http.MethodPatch || !strings.HasSuffix(r.URL.Path, "/99") || update.HeadSHA != "" || update.Conclusion != "neutral" || update.ExternalID != remote.ExternalID {
			t.Errorf("same head check: %s %s %+v", r.Method, r.URL.Path, update)
		}
		remote = update
		_, _ = w.Write([]byte(`{"id":99}`))
	})
	writer.AppID = 7
	service := NewRecoveryService(&RealService{Installs: installs, CIPullRequests: provider, BranchHeads: provider, Checks: writer}, nil, nil)
	req := &githubdpb.WritePostgresMigrationCheckRequest{AccountId: "owner", InstallationId: 41, RepoFullName: live.BaseRepository, RepoId: live.BaseRepositoryID,
		PrNumber: live.Number, BaseBranch: live.BaseBranch, BaseSha: live.BaseSHA, HeadSha: live.HeadSHA, BindingId: binding, AppSlug: "orders", Status: "passed", RunId: run}
	if err := service.WritePostgresMigrationCheck(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	provider.baseHead = strings.Repeat("d", 40)
	if err := service.WritePostgresMigrationCheck(t.Context(), req); api.AsProblem(err) == nil || api.AsProblem(err).Code != "rehearsal_stale" {
		t.Fatalf("old verdict was accepted: %v", err)
	}
	req.BaseSha, req.Status, req.Code, req.RunId = provider.baseHead, "stale", "commit_pair_changed", ""
	if err := service.WritePostgresMigrationCheck(t.Context(), req); err != nil {
		t.Fatal(err)
	}
}
