package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestFollowPreviewReportsUnavailableBuildLogs(t *testing.T) {
	const deployment = "11111111-1111-4111-8111-111111111111"
	const build = "22222222-2222-4222-8222-222222222222"
	const cursor = "7"
	commit := strings.Repeat("a", 40)
	for _, tt := range []struct {
		name, logStatus, watchStatus string
		noWait                       bool
		exit                         int
	}{
		{name: "unavailable", logStatus: api.PreviewBuildLogsUnavailable, watchStatus: "logs_unavailable", exit: 1},
		{name: "unavailable snapshot", logStatus: api.PreviewBuildLogsUnavailable, watchStatus: "logs_unavailable", noWait: true, exit: 1},
		{name: "available end of stream", logStatus: api.PreviewBuildLogsAvailable, watchStatus: "complete"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			deployReliabilityCLI(t, func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if r.Method != http.MethodGet || r.URL.Path != "/v1/releases/rebuild-lookup" ||
					q.Get("deployment_id") != deployment || q.Get("build_id") != build || q.Get("after_seq") != cursor {
					t.Errorf("unexpected log read: %s %s", r.Method, r.URL)
					http.NotFound(w, r)
					return
				}
				_ = json.NewEncoder(w).Encode(api.PreviewReleaseLookup{
					Status: api.PreviewReleaseFound, Repository: "octo/shop", CommitSHA: commit,
					SourceURL: "https://gregale.dev/dashboard/apps/pr-42-api/deployments/" + deployment,
					Preview: &api.ReleasePreview{ParentApp: "api", ParentAppID: "33333333-3333-4333-8333-333333333333",
						PreviewApp: "pr-42-api", PreviewAppID: "44444444-4444-4444-8444-444444444444",
						PRNumber: 42, DeploymentID: deployment, CommitSHA: commit, Status: "live",
						Readiness: api.PreviewReadinessReady, BuildID: build,
						BuildLogPage: &api.PreviewBuildLogPage{BuildID: build, Status: tt.logStatus, AfterSeq: cursor, NextAfterSeq: cursor}},
				})
			})
			args := []string{"--json", "release", "follow", "--preview", "--repo", "octo/shop", "--commit", commit,
				"--app", "api", "--deployment", deployment, "--logs", "--build-id", build, "--after-seq", cursor, "--timeout", "5s"}
			if tt.noWait {
				args = append(args, "--no-wait")
			}
			code, stdout, stderr := capturePreviewRun(t, args)
			var report previewFollowResult
			if err := json.Unmarshal([]byte(stdout), &report); err != nil || code != tt.exit ||
				report.WatchStatus != tt.watchStatus || report.BuildLogsStatus != tt.logStatus ||
				report.Resume.DeploymentID != deployment || report.Resume.BuildID != build || report.Resume.AfterSeq != cursor {
				t.Fatalf("exit %d, stdout %q, stderr %q (%v)", code, stdout, stderr, err)
			}
		})
	}
}
