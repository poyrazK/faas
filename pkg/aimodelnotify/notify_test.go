// adr: 20261223123851 amendment 1 — one email per level says what is left and
// what to do; a failed send keeps the claim; an unverified address is skipped.
package aimodelnotify

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/aimodels"
	"github.com/onebox-faas/faas/pkg/state"
)

type fake struct {
	due      []aimodels.BalanceNotice
	finished []string
	keys     []string
	mailErr  error
}

func (f *fake) ClaimBalanceNotices(context.Context, int, time.Duration) ([]aimodels.BalanceNotice, error) {
	return f.due, nil
}

func (f *fake) FinishBalanceNotice(_ context.Context, n aimodels.BalanceNotice) error {
	f.finished = append(f.finished, n.AccountID)
	return nil
}

func (f *fake) AccountByID(_ context.Context, id string) (state.Account, error) {
	now := time.Now()
	switch id {
	case "verified":
		return state.Account{ID: id, Email: "a@example.com", EmailVerifiedAt: &now}, nil
	case "unverified":
		return state.Account{ID: id, Email: "b@example.com"}, nil
	}
	return state.Account{}, state.ErrNotFound
}

func (f *fake) SendEmail(_ context.Context, _, _, _, key string) error {
	if f.mailErr == nil {
		f.keys = append(f.keys, key)
	}
	return f.mailErr
}

func TestNotifier(t *testing.T) {
	f := &fake{}
	for _, id := range []string{"verified", "unverified", "deleted"} {
		f.due = append(f.due, aimodels.BalanceNotice{AccountID: id, Level: aimodels.LevelLow, FilledAt: time.Unix(7, 0)})
	}
	var outcomes []string
	n := &Notifier{Notices: f, Accounts: f, Mail: f, Outcome: func(o string) { outcomes = append(outcomes, o) }}
	if err := n.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(outcomes, []string{OutcomeSent, OutcomeSkipped, OutcomeSkipped}) || len(f.finished) != 3 ||
		!slices.Equal(f.keys, []string{"ai-model-balance-verified-low-7"}) {
		t.Fatalf("outcomes %v, finished %v, keys %v", outcomes, f.finished, f.keys)
	}
	f.finished, outcomes, f.mailErr = nil, nil, errors.New("mail down")
	if err := n.RunOnce(t.Context()); err == nil || outcomes[0] != OutcomeFailed || slices.Contains(f.finished, "verified") {
		t.Fatalf("a failed send must stay claimed: %v %v %v", err, outcomes, f.finished)
	}
}

func TestMessage(t *testing.T) {
	december := time.Date(2026, 12, 31, 23, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		notice        aimodels.BalanceNotice
		subject       string
		want, without []string
	}{
		"low": {aimodels.BalanceNotice{Level: aimodels.LevelLow, AvailableMillicents: 199_999, AllowanceMillicents: 500_000, IntegrationID: "int-1"},
			"is running low", []string{"$1.99 left", "allowance of $5.00 starts again on January 1", "gregale ai usage int-1"}, []string{"until there is money"}},
		"almost": {aimodels.BalanceNotice{Level: aimodels.LevelOut, AvailableMillicents: 900},
			"is almost used up", []string{"less than $0.01 left", "longest possible answer"}, []string{"allowance", "ai usage"}},
		"empty": {aimodels.BalanceNotice{Level: aimodels.LevelOut},
			"is used up", []string{"$0.00 left", "are refused until there is money", "gregale ai credit"}, []string{"longest possible answer"}},
	} {
		subject, body := Message(tc.notice, december)
		if !strings.HasSuffix(subject, tc.subject) {
			t.Errorf("%s: subject %q", name, subject)
		}
		for _, w := range tc.want {
			if !strings.Contains(body, w) {
				t.Errorf("%s: body lacks %q:\n%s", name, w, body)
			}
		}
		for _, w := range tc.without {
			if strings.Contains(body, w) {
				t.Errorf("%s: body has %q:\n%s", name, w, body)
			}
		}
	}
}
