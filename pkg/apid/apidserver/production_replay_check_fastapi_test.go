//go:build !no_pg

package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubd"
)

func TestProductionReplayComparisonCheckFastAPI(t *testing.T) {
	t.Run("aborted", func(t *testing.T) {
		testPreviewProductionHandoffFastAPI(t, true, true, previewProductionReplayComparisonCheck)
	})
	t.Run("verified", func(t *testing.T) {
		testPreviewProductionHandoffFastAPI(t, true, false, previewProductionReplayComparisonCheck)
	})
}

type comparisonCheckPublisher struct {
	t                     *testing.T
	fixture               productionDiagnosisFixture
	canary                *comparisonCanaryFixture
	candidate, comparison string
	provider              *comparisonCheckProvider
}

func newComparisonCheckPublisher(ctx context.Context, t *testing.T, f productionDiagnosisFixture, canary *comparisonCanaryFixture, candidate, comparison string) *comparisonCheckPublisher {
	t.Helper()
	d, err := f.admin.GetDeployment(ctx, candidate)
	if err != nil {
		t.Fatal(err)
	}
	return &comparisonCheckPublisher{t: t, fixture: f, canary: canary, candidate: candidate, comparison: comparison,
		provider: &comparisonCheckProvider{commit: d.CommitSHA, key: "gregale/production-verification/" + candidate}}
}

func (p *comparisonCheckPublisher) publish(ctx context.Context, status string, fragments ...string) {
	if p == nil {
		return
	}
	t := p.t
	t.Helper()
	// Recreate the publisher and token cache for each wakeup. Only the
	// provider and the database retain the check ID across calls.
	checks := &githubd.ChecksAPI{AppID: 42, HTTP: p.provider, Tokens: githubd.NewTokenCache(comparisonCheckToken{}, time.Minute)}
	for {
		job, err := p.canary.checks.Claim(ctx)
		if errors.Is(err, githubd.ErrNoCheckUpdate) {
			t.Fatalf("the %s comparison evidence did not wake the existing production check", status)
		}
		if err != nil {
			t.Fatal(err)
		}
		if job.DeploymentID == p.candidate {
			if err := checks.SyncProductionVerificationCheck(ctx, p.canary.publisherPool, job.DeploymentID); err != nil {
				t.Fatal(err)
			}
		}
		if err := p.canary.checks.Complete(ctx, job); err != nil {
			t.Fatal(err)
		}
		if job.DeploymentID == p.candidate {
			break
		}
	}

	run := p.provider.run
	conclusion := ""
	switch status {
	case api.ReleaseGitHubCheckAborted, api.ReleaseGitHubCheckFailed:
		conclusion = "failure"
	case api.ReleaseGitHubCheckVerified:
		conclusion = "success"
	}
	if p.provider.creates != 1 || run.ID != 72 || run.Conclusion != conclusion ||
		(conclusion == "" && run.Status != "in_progress") || (conclusion != "" && run.Status != "completed") {
		t.Fatalf("production check identity or conclusion changed: %+v (%d creates)", run, p.provider.creates)
	}
	if want := "https://" + githubd.PlatformDomain() + api.ReleaseDashboardPath(p.candidate); run.DetailsURL != want {
		t.Fatalf("GitHub check links to %q, want the exact release timeline %q", run.DetailsURL, want)
	}
	for _, part := range fragments {
		if !strings.Contains(run.Output.Summary, part) {
			t.Fatalf("GitHub %s check omitted %q: %s", status, part, run.Output.Summary)
		}
	}
	var cli api.ReleaseTimeline
	raw, stderr, err := p.fixture.runCLI("release", "timeline", p.candidate, "--app", p.fixture.app.Slug)
	if err != nil || json.Unmarshal(raw, &cli) != nil || cli.Evidence == nil {
		t.Fatalf("could not read the comparison from the CLI timeline: %s %s (%v)", raw, stderr, err)
	}
	var mcp struct {
		ReleaseEvidence *api.ReleaseEvidence `json:"release_evidence"`
		ReleaseAction   *struct {
			Tool      string            `json:"tool"`
			Arguments map[string]string `json:"arguments"`
		} `json:"release_action"`
	}
	p.fixture.call("gregale_get_deployment", map[string]any{"deployment_id": p.candidate}, &mcp)
	evidence := cli.Evidence.ComparisonRepair
	if evidence == nil || evidence.ComparisonID != p.comparison || evidence.Status != status || evidence.Message != run.Output.Summary ||
		mcp.ReleaseEvidence == nil || !reflect.DeepEqual(evidence, mcp.ReleaseEvidence.ComparisonRepair) ||
		cli.Evidence.GitHubProductionCheck == nil || !strings.HasSuffix(cli.Evidence.GitHubProductionCheck.URL, "/runs/72") ||
		!reflect.DeepEqual(cli.Evidence.GitHubProductionCheck, mcp.ReleaseEvidence.GitHubProductionCheck) {
		t.Fatalf("CLI, GitHub, and MCP disagreed on the %s comparison: CLI %+v, GitHub %+v, MCP %+v", status, evidence, run, mcp.ReleaseEvidence)
	}
	if status != api.ReleaseGitHubCheckVerified && (mcp.ReleaseAction == nil || mcp.ReleaseAction.Tool != "gregale_get_production_comparison_draft" ||
		mcp.ReleaseAction.Arguments["comparison_id"] != p.comparison) {
		t.Fatalf("MCP did not offer a lookup for the exact comparison: %+v", mcp.ReleaseAction)
	}
	t.Logf("GitHub check %d, CLI and MCP agree on %s: %s", run.ID, status, evidence.Message)
}

type comparisonCheckToken struct{}

func (comparisonCheckToken) ExchangeInstallationToken(_ context.Context, id int64) (string, time.Time, error) {
	if id != 77 {
		return "", time.Time{}, fmt.Errorf("unexpected installation %d", id)
	}
	return "fixture", time.Now().Add(time.Hour), nil
}

type comparisonCheckRun struct {
	ID         int64  `json:"id"`
	HeadSHA    string `json:"head_sha"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	ExternalID string `json:"external_id"`
	DetailsURL string `json:"details_url"`
	Output     struct {
		Summary string `json:"summary"`
	} `json:"output"`
}

type comparisonCheckProvider struct {
	commit, key string
	run         comparisonCheckRun
	creates     int
}

func (p *comparisonCheckProvider) Do(r *http.Request) (*http.Response, error) {
	request := httptest.NewRecorder()
	request.Header().Set("Content-Type", "application/json")
	if !strings.HasPrefix(r.URL.Path, "/repos/octo/fastapi/") {
		return nil, fmt.Errorf("unexpected GitHub path %s", r.URL.Path)
	}
	if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/commits/"+p.commit+"/check-runs") {
		if err := json.NewEncoder(request).Encode(map[string]any{"check_runs": []comparisonCheckRun{}}); err != nil {
			return nil, err
		}
		return request.Result(), nil
	}
	var run comparisonCheckRun
	if err := json.NewDecoder(r.Body).Decode(&run); err != nil {
		return nil, err
	}
	if run.ExternalID != p.key {
		return nil, fmt.Errorf("unexpected check identity %s", run.ExternalID)
	}
	switch {
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/check-runs") && run.HeadSHA == p.commit:
		p.creates++
		request.WriteHeader(http.StatusCreated)
	case r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/check-runs/72") && p.run.ID == 72:
		run.HeadSHA = p.run.HeadSHA
		request.WriteHeader(http.StatusOK)
	default:
		return nil, fmt.Errorf("unexpected check request %s %s", r.Method, r.URL.Path)
	}
	run.ID = 72
	p.run = run
	if err := json.NewEncoder(request).Encode(run); err != nil {
		return nil, err
	}
	return request.Result(), nil
}
