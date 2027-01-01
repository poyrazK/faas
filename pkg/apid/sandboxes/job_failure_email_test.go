// adr: 20261223224611
package sandboxes_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type failureEmailFixture struct {
	*pullRequestFixture
	recorded bool
	notice   *agentstore.SandboxJobBranchNotice
	saved    int
	outcome  string
}

func (s *failureEmailFixture) RecordSandboxJobBranchHealth(context.Context) (int64, error) {
	s.recorded = true
	return 0, nil
}

func (s *failureEmailFixture) ClaimSandboxJobBranchNotice(context.Context) (agentstore.SandboxJobBranchNotice, error) {
	if s.notice == nil {
		return agentstore.SandboxJobBranchNotice{}, agentstore.ErrNotFound
	}
	n := *s.notice
	s.notice = nil
	return n, nil
}

func (s *failureEmailFixture) SandboxJobBranchFailures(context.Context, agentstore.SandboxJobBranchNotice) ([]agentstore.SandboxJobBranchFailure, error) {
	return []agentstore.SandboxJobBranchFailure{
		{Matrix: "NODE=20,OS=a", Reason: api.SandboxJobFailureCommandExit, JobID: "job-1"},
		{Matrix: "NODE=22,OS=a", Workflow: "ci", Reason: "Not a <field>", WorkflowRunID: "run-1"},
	}, nil
}

func (s *failureEmailFixture) SaveSandboxJobBranchNotice(context.Context, agentstore.SandboxJobBranchNotice) error {
	s.saved++
	return nil
}

func (s *failureEmailFixture) FinishSandboxJobBranchNotice(_ context.Context, _ agentstore.SandboxJobBranchNotice, outcome string, delay time.Duration) error {
	s.outcome = outcome + " " + delay.String()
	return nil
}

func TestJobFailureEmail(t *testing.T) {
	sha := strings.Repeat("a", 40)
	failing := agentstore.SandboxJobBranchNotice{AccountID: account, Definition: "ci", Repository: "acme/api", RepositoryID: 42, Event: agentstore.SandboxJobEventPush,
		Branch: "main", HeadSHA: sha, State: agentstore.SandboxJobBranchFailing, ChangedAt: time.Unix(1, 0), Attempts: 1}
	for _, tc := range []struct {
		name    string
		edit    func(*agentstore.SandboxJobBranchNotice)
		people  int
		err     error
		outcome string
		saved   int
		subject string
		body    []string
	}{
		{"failing", func(*agentstore.SandboxJobBranchNotice) {}, 1, nil, "sent 0s", 1, "Sandbox job ci fails on main",
			[]string{"started to fail for pushes to main", sha, "ci (NODE=20, OS=a): a command failed.", "https://x/job-1", "gregale sandbox job logs job-1",
				"ci (NODE=22, OS=a): the job failed.", "gregale workflow status run-1", "--no-failure-email"}},
		{"passing", func(n *agentstore.SandboxJobBranchNotice) { n.State = agentstore.SandboxJobBranchPassing }, 1, nil, "sent 0s", 1,
			"Sandbox job ci passes again on main", []string{"passes again for pushes to main", sha}},
		{"schedule that did not start", func(n *agentstore.SandboxJobBranchNotice) {
			n.Event, n.HeadSHA, n.ScheduleError = agentstore.SandboxJobEventSchedule, "", agentstore.SandboxJobPullRequestBranchDeleted
		}, 1, nil, "sent 0s", 1, "Sandbox job ci fails on main", []string{"its schedule on main", "did not start: the branch does not exist."}},
		{"second attempt keeps its text", func(n *agentstore.SandboxJobBranchNotice) { n.Subject, n.Body = "first", "first body" }, 1, nil, "sent 0s", 0, "first", []string{"first body"}},
		{"nobody to mail", func(*agentstore.SandboxJobBranchNotice) {}, 0, nil, "skipped 0s", 1, "Sandbox job ci fails on main", nil},
		{"mail service away", func(*agentstore.SandboxJobBranchNotice) {}, 0, errors.New("down"), "pending 1m0s", 1, "Sandbox job ci fails on main", nil},
		{"last attempt", func(n *agentstore.SandboxJobBranchNotice) { n.Attempts = api.SandboxJobFailureEmailAttemptsMax }, 0, errors.New("down"), "failed 1m0s", 1, "Sandbox job ci fails on main", nil},
		{"last attempt reached someone", func(n *agentstore.SandboxJobBranchNotice) { n.Attempts = api.SandboxJobFailureEmailAttemptsMax }, 1, errors.New("down"), "sent 1m0s", 1, "Sandbox job ci fails on main", nil},
		{"turned off meanwhile", func(n *agentstore.SandboxJobBranchNotice) { n.Skip = true }, 1, nil, "skipped 0s", 0, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPullRequestTest(t)
			notice := failing
			tc.edit(&notice)
			s := &failureEmailFixture{pullRequestFixture: f.s, notice: &notice}
			var subject, body, key string
			f.h.Jobs, f.h.JobFailureMail = s, &sandboxes.JobFailureMail{Enabled: func() bool { return true }, JobURL: func(id string) string { return "https://x/" + id },
				Send: func(_ context.Context, owner, k, sub, b string) (int, error) {
					if owner != account {
						t.Errorf("mailed %s", owner)
					}
					key, subject, body = k, sub, b
					return tc.people, tc.err
				}}
			if err := f.h.ProcessJobFailureEmails(t.Context()); err != nil {
				t.Fatal(err)
			}
			if !s.recorded || s.outcome != tc.outcome || s.saved != tc.saved || subject != tc.subject || (key == "") != (tc.subject == "") {
				t.Fatalf("recorded %t, outcome %q, saved %d, subject %q, key %q", s.recorded, s.outcome, s.saved, subject, key)
			}
			for _, want := range tc.body {
				if !strings.Contains(body, want) {
					t.Errorf("the email has no %q:\n%s", want, body)
				}
			}
			if strings.Contains(body, "<field>") {
				t.Errorf("the email holds a raw reason:\n%s", body)
			}
		})
	}

	// Switched off, nothing is recorded.
	f := newPullRequestTest(t)
	s := &failureEmailFixture{pullRequestFixture: f.s}
	f.h.Jobs, f.h.JobFailureMail = s, &sandboxes.JobFailureMail{Enabled: func() bool { return false }}
	if err := f.h.ProcessJobFailureEmails(t.Context()); err != nil || s.recorded {
		t.Fatalf("switched off, recorded %t %v", s.recorded, err)
	}
}
