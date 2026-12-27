// adr: 20261223224611
package sandboxes_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const skippedRun = "finish success paths_unchanged"

// changedPaths answers comparisons with base as the merge base.
func changedPaths(t *testing.T, f *pullRequestTest, base, wantFrom string, files ...string) {
	t.Helper()
	f.h.PipelineChanges = func(_ context.Context, b ci.GitHubBinding, from, to string) (ci.ChangedFiles, error) {
		if b.AccountID != account || b.InstallationID != 7 || b.Repository != "acme/api" || to != f.s.run.HeadSHA || from != wantFrom && from != base {
			t.Errorf("compared %s..%s of %+v", from, to, b)
		}
		out := ci.ChangedFiles{BaseSHA: from, HeadSHA: to, MergeBaseSHA: base, Complete: true}
		for _, file := range files {
			out.Files = append(out.Files, ci.ChangedFile{Path: file, Status: "modified"})
		}
		return out, nil
	}
}

func TestPullRequestPaths(t *testing.T) {
	mergeBase, mainHead := strings.Repeat("c", 40), strings.Repeat("d", 40)
	for _, tc := range []struct {
		name, want string
		files      []string
		edit       func(*pullRequestTest)
	}{
		{"a matching file", "start", []string{"docs/a.md", "web/app.ts"}, nil},
		{"no matching file", skippedRun, []string{"docs/a.md"}, nil},
		{"only excluded files", skippedRun, []string{"web/README.md"}, nil},
		{"no filter", "start", []string{"docs/a.md"}, func(f *pullRequestTest) { f.s.trigger.Changes = nil }},
		{"Re-run", "start", []string{"docs/a.md"}, func(f *pullRequestTest) { f.s.run.Forced = true }},
		{"older run still stopping", "delay 2s ", []string{"docs/a.md"}, func(f *pullRequestTest) { f.s.live = 1 }},
		{"base branch gone", "start", []string{"docs/a.md"}, func(f *pullRequestTest) {
			f.h.PipelineHead = func(context.Context, ci.GitHubBinding, string) (string, bool, error) { return "", false, nil }
		}},
		{"no comparison", "start", nil, func(f *pullRequestTest) {
			f.h.PipelineChanges = func(context.Context, ci.GitHubBinding, string, string) (ci.ChangedFiles, error) {
				return ci.ChangedFiles{}, errors.New("too large")
			}
		}},
		{"nothing to merge", skippedRun, nil, func(f *pullRequestTest) { changedPaths(t, f, f.s.run.HeadSHA, mainHead) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPullRequestTest(t)
			f.s.trigger.Changes = &api.SandboxChanges{Include: []string{"web/**"}, Exclude: []string{"**/*.md"}}
			f.h.PipelineHead = func(_ context.Context, _ ci.GitHubBinding, branch string) (string, bool, error) {
				if branch != "main" {
					t.Errorf("read branch %s", branch)
				}
				return mainHead, true, nil
			}
			changedPaths(t, f, mergeBase, mainHead, tc.files...)
			if tc.edit != nil {
				tc.edit(f)
			}
			f.step(t, tc.want)
		})
	}
}

func TestPushPaths(t *testing.T) {
	passed := strings.Repeat("c", 40)
	for _, tc := range []struct {
		name, want string
		files      []string
		edit       func(*pullRequestTest)
	}{
		{"a matching file", "start", []string{"web/app.ts"}, nil},
		{"no matching file", skippedRun, []string{"docs/a.md"}, nil},
		{"no commit passed yet", "start", []string{"docs/a.md"}, func(f *pullRequestTest) { f.s.baseline = "" }},
		{"rewritten branch", "start", []string{"docs/a.md"}, func(f *pullRequestTest) { changedPaths(t, f, strings.Repeat("e", 40), passed, "docs/a.md") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _, _ := newPushTest(t)
			f.s.trigger.Changes = &api.SandboxChanges{Include: []string{"web/**"}}
			f.s.baseline = passed
			changedPaths(t, f, passed, passed, tc.files...)
			if tc.edit != nil {
				tc.edit(f)
			}
			f.step(t, tc.want)
		})
	}
}

func TestSchedulesIgnorePaths(t *testing.T) {
	f, _, _ := newPushTest(t)
	f.s.run.Event = agentstore.SandboxJobEventSchedule
	f.s.trigger.Schedule = &api.SandboxJobSchedule{Cron: "0 3 * * *", Branch: "main"}
	f.s.trigger.Changes = &api.SandboxChanges{Include: []string{"web/**"}}
	f.s.baseline = strings.Repeat("c", 40)
	changedPaths(t, f, f.s.baseline, f.s.baseline, "docs/a.md")
	f.step(t, "start")
}
