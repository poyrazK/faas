// adr: 20261223224611
package sandboxes_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type scheduleFixture struct {
	*pullRequestFixture
	due      agentstore.SandboxJobDueSchedule
	startErr error
}

func (s *scheduleFixture) ClaimSandboxJobSchedule(context.Context) (agentstore.SandboxJobDueSchedule, error) {
	return s.due, nil
}

func (s *scheduleFixture) StartSandboxJobSchedule(_ context.Context, _ agentstore.SandboxJobDueSchedule, sha string, next time.Time) error {
	s.did = "start " + sha[:4] + " next " + next.Format(time.RFC3339)
	return s.startErr
}

func (s *scheduleFixture) SkipSandboxJobSchedule(_ context.Context, _ agentstore.SandboxJobDueSchedule, next time.Time, reason string) error {
	s.did = "skip " + reason + " next " + next.Format(time.RFC3339)
	return nil
}

func (s *scheduleFixture) DelaySandboxJobSchedule(_ context.Context, _ agentstore.SandboxJobDueSchedule, d time.Duration, reason string) error {
	s.did = "delay " + d.String() + " " + reason
	return nil
}

func TestProcessJobSchedule(t *testing.T) {
	const next = " next 2026-12-26T03:00:00Z"
	head, found, headErr := strings.Repeat("a", 40), true, error(nil)
	for _, tc := range []struct {
		name, want string
		edit       func(f *pullRequestTest, s *scheduleFixture)
	}{
		{"due", "start aaaa" + next, func(*pullRequestTest, *scheduleFixture) {}},
		{"late but in time", "start aaaa" + next, func(_ *pullRequestTest, s *scheduleFixture) { s.due.Late = time.Hour }},
		{"too late", "skip missed" + next, func(_ *pullRequestTest, s *scheduleFixture) { s.due.Late = time.Hour + time.Second }},
		{"tried for too long", "skip github_unavailable" + next, func(_ *pullRequestTest, s *scheduleFixture) {
			s.due.Late, s.due.Schedule.LastError = 2*time.Hour, agentstore.SandboxJobPullRequestGitHubUnavailable
		}},
		{"GitHub is away", "delay 1m0s github_unavailable", func(*pullRequestTest, *scheduleFixture) { headErr = errors.New("down") }},
		{"deleted branch", "skip branch_deleted" + next, func(*pullRequestTest, *scheduleFixture) { head, found = "", false }},
		{"sandbox jobs no longer allowed", "skip account_inactive" + next, func(f *pullRequestTest, _ *scheduleFixture) {
			f.h.JobSchedulesAllowed = func(state.Account) bool { return false }
		}},
		{"moved to Free", "skip account_inactive" + next, func(f *pullRequestTest, _ *scheduleFixture) {
			f.h.JobAccount = func(context.Context, string) (state.Account, error) {
				return state.Account{ID: account, Plan: api.PlanFree, Status: state.AccountActive}, nil
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			head, found, headErr = strings.Repeat("a", 40), true, nil
			f := newPullRequestTest(t)
			s := &scheduleFixture{pullRequestFixture: f.s, due: agentstore.SandboxJobDueSchedule{AccountID: account, Definition: "ci",
				Repository: "acme/api", RepositoryID: 42, InstallationID: 7, Schedule: api.SandboxJobSchedule{Cron: "0 3 * * *", Timezone: "UTC", Branch: "main"}}}
			f.h.Jobs, f.h.Now = s, func() time.Time { return time.Date(2026, 12, 25, 3, 0, 5, 0, time.UTC) }
			f.h.PipelineHead = func(_ context.Context, b ci.GitHubBinding, branch string) (string, bool, error) {
				if b.AccountID != account || b.InstallationID != 7 || b.Repository != "acme/api" || branch != "main" {
					t.Errorf("read branch %s of %+v", branch, b)
				}
				return head, found, headErr
			}
			tc.edit(f, s)
			if err := f.h.ProcessJobSchedule(t.Context()); err != nil || s.did != tc.want {
				t.Fatalf("did %q %v, want %q", s.did, err, tc.want)
			}
		})
	}

	t.Run("too many runs wait", func(t *testing.T) {
		head, found, headErr = strings.Repeat("a", 40), true, nil
		f := newPullRequestTest(t)
		s := &scheduleFixture{pullRequestFixture: f.s, startErr: &agentstore.LimitError{Limit: agentstore.SandboxJobPullRequestRunLimit},
			due: agentstore.SandboxJobDueSchedule{AccountID: account, Schedule: api.SandboxJobSchedule{Cron: "0 3 * * *", Branch: "main"}}}
		f.h.Jobs = s
		f.h.PipelineHead = func(context.Context, ci.GitHubBinding, string) (string, bool, error) { return head, true, nil }
		if err := f.h.ProcessJobSchedule(t.Context()); err != nil || s.did != "delay 1m0s "+agentstore.SandboxJobPullRequestRunLimit {
			t.Fatalf("did %q %v", s.did, err)
		}
		// Switched off, nothing is claimed.
		s.did, f.h.JobPullRequests = "", false
		if err := f.h.ProcessJobSchedule(t.Context()); !errors.Is(err, agentstore.ErrNotFound) || s.did != "" {
			t.Fatalf("switched off, did %q %v", s.did, err)
		}
	})
}

func TestScheduledRunTestsItsCommit(t *testing.T) {
	f, head, _ := newPushTest(t)
	f.s.trigger.PushBranches, f.s.trigger.Schedule = nil, &api.SandboxJobSchedule{Cron: "0 3 * * *", Branch: "main"}
	f.s.run.Event = agentstore.SandboxJobEventSchedule
	*head = strings.Repeat("b", 40) // A push meanwhile does not cancel the run.
	f.step(t, "start")
	if req := f.jobs.job.Request; req.Ref != f.pr.HeadSHA || req.PullRequest.Branch != "main" || !strings.HasPrefix(req.Concurrency.Group, "tests schedule/") {
		t.Fatalf("job request %+v", req)
	}

	f, _, _ = newPushTest(t)
	f.s.run.Event = agentstore.SandboxJobEventSchedule
	f.step(t, "finish cancelled trigger_removed")
}
