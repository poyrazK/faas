package agentapprovalnotify

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type fakeRolloutNotices struct {
	due      []agentstore.RolloutNotice
	finished []string
}

func (f *fakeRolloutNotices) ClaimRolloutNotices(context.Context, int, time.Duration) ([]agentstore.RolloutNotice, error) {
	return f.due, nil
}

func (f *fakeRolloutNotices) FinishRolloutNotice(_ context.Context, id string) error {
	f.finished = append(f.finished, id)
	return nil
}

type rolloutAccounts map[string]state.Account

func (r rolloutAccounts) AccountByID(_ context.Context, id string) (state.Account, error) {
	if a, ok := r[id]; ok {
		return a, nil
	}
	return state.Account{}, state.ErrNotFound
}

type rolloutMail struct {
	err    error
	bodies []string
}

func (m *rolloutMail) SendEmail(_ context.Context, _, subject, body, _ string) error {
	if m.err != nil {
		return m.err
	}
	m.bodies = append(m.bodies, subject+"\n"+body)
	return nil
}

func TestRolloutNotices(t *testing.T) {
	verified := time.Now()
	notice := func(id, account, reason string, attempts int) agentstore.RolloutNotice {
		return agentstore.RolloutNotice{ID: id, AccountID: account, App: "shop", Attempts: attempts, AgentRollout: api.AgentRollout{Agent: "triage", Reason: reason,
			Settings: api.AgentRolloutSettings{MaxSpendIncrease: 50}, Old: api.AgentRolloutSide{Version: 1, Finished: 40, Failed: 1, ModelSpendMillicents: 1_234_000},
			New: api.AgentRolloutSide{Version: 2, Finished: 5, Failed: 3}}}
	}
	accounts := rolloutAccounts{"a": {ID: "a", Email: "a@example.com", EmailVerifiedAt: &verified}, "unverified": {ID: "unverified", Email: "b@example.com"}}
	n := &fakeRolloutNotices{due: []agentstore.RolloutNotice{notice("1", "a", api.AgentRolloutReasonFailures, 1), notice("2", "a", api.AgentRolloutReasonSpend, 1),
		notice("3", "unverified", api.AgentRolloutReasonFailures, 1), notice("4", "gone", api.AgentRolloutReasonFailures, 1)}}
	mail := &rolloutMail{}
	outcomes := map[string]int{}
	notifier := &RolloutNotifier{Notices: n, Accounts: accounts, Mail: mail, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Outcome: func(o string) { outcomes[o]++ }}
	if err := notifier.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(n.finished) != 4 || outcomes[OutcomeSent] != 2 || outcomes[OutcomeSkipped] != 2 || len(mail.bodies) != 2 {
		t.Fatalf("finished %v, outcomes %v, %d mails", n.finished, outcomes, len(mail.bodies))
	}
	for _, want := range []string{"went back to version 1", "failed more often", "3 of 5 finished runs failed", "$12.34", "shop stays live", "rollout promote triage"} {
		if !strings.Contains(mail.bodies[0], want) {
			t.Errorf("mail lacks %q:\n%s", want, mail.bodies[0])
		}
	}
	if !strings.Contains(mail.bodies[1], "over 50% more") {
		t.Errorf("spend mail:\n%s", mail.bodies[1])
	}

	graded := notice("7", "a", api.AgentRolloutReasonScore, 1)
	graded.Old.Scores = []api.AgentRolloutScore{{Name: "tone", Runs: 9, Average: 0.9}, {Name: "accuracy", Runs: 9, Average: 0.8}}
	graded.New.Scores = []api.AgentRolloutScore{{Name: "tone", Runs: 5, Average: 0.9}, {Name: "accuracy", Runs: 5, Average: 0.6}}
	if _, body := rolloutMessage(graded); !strings.Contains(body, "scored lower on accuracy than version 1 (average 0.60, was 0.80)") || !strings.Contains(body, "accuracy: average 0.60 of 5 graded runs") {
		t.Errorf("score mail:\n%s", body)
	}

	// A mail that cannot be sent is tried again, and then given up.
	mail.err = errors.New("down")
	n.finished, n.due = nil, []agentstore.RolloutNotice{notice("5", "a", api.AgentRolloutReasonFailures, 1), notice("6", "a", api.AgentRolloutReasonFailures, api.AgentRolloutNoticeAttempts)}
	if err := notifier.RunOnce(t.Context()); err != nil || strings.Join(n.finished, " ") != "6" || outcomes[OutcomeFailed] != 2 {
		t.Fatalf("finished %v, outcomes %v, %v", n.finished, outcomes, err)
	}
}
