// adr: 20261202083459
package sandboxchallengenotify_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/sandboxchallengenotify"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type fakeChallenges struct {
	due      []agentstore.BrowserChallenge
	finished map[string]string
	retried  []string
}

func (f *fakeChallenges) ClaimSandboxBrowserChallenges(context.Context, int, time.Duration) ([]agentstore.BrowserChallenge, error) {
	out := f.due
	f.due = nil
	return out, nil
}

func (f *fakeChallenges) FinishSandboxBrowserChallenge(_ context.Context, id, outcome, _ string) error {
	f.finished[id] = outcome
	return nil
}

func (f *fakeChallenges) RetrySandboxBrowserChallenge(_ context.Context, id, _ string, _ time.Duration, _ int) error {
	f.retried = append(f.retried, id)
	return nil
}

type fakeAccounts map[string]state.Account

func (f fakeAccounts) AccountByID(_ context.Context, id string) (state.Account, error) {
	a, ok := f[id]
	if !ok {
		return state.Account{}, state.ErrNotFound
	}
	return a, nil
}

type fakeMail struct {
	sent []string
	fail error
}

func (f *fakeMail) SendEmail(_ context.Context, to, subject, body, key string) error {
	if f.fail != nil {
		return f.fail
	}
	f.sent = append(f.sent, to+"|"+subject+"|"+body+"|"+key)
	return nil
}

func TestChallengesEmailTheAccountWithHowToOpenTheLiveView(t *testing.T) {
	verified := time.Now()
	accounts := fakeAccounts{
		"acct-1": {ID: "acct-1", Email: "owner@example.com", EmailVerifiedAt: &verified},
		"acct-2": {ID: "acct-2", Email: "unverified@example.com"},
	}
	at := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	challenges := &fakeChallenges{finished: map[string]string{}, due: []agentstore.BrowserChallenge{
		{ID: "c-1", AccountID: "acct-1", SandboxID: "sbx-1", Provider: "cloudflare", PageOrigin: "https://shop.example", CreatedAt: at},
		{ID: "c-2", AccountID: "acct-2", SandboxID: "sbx-2", Provider: "recaptcha", CreatedAt: at},
		{ID: "c-3", AccountID: "acct-gone", SandboxID: "sbx-3", Provider: "hcaptcha", CreatedAt: at},
	}}
	mail := &fakeMail{}
	var outcomes []string
	n := &sandboxchallengenotify.Notifier{Challenges: challenges, Accounts: accounts, Mail: mail,
		Outcome: func(o string) { outcomes = append(outcomes, o) }}
	if err := n.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(mail.sent) != 1 {
		t.Fatalf("sent %d emails, want 1: %q", len(mail.sent), mail.sent)
	}
	got := mail.sent[0]
	for _, want := range []string{"owner@example.com|", "sbx-1", "cloudflare", "https://shop.example",
		"gregale sandbox browser watch sbx-1 --control", "every 15 minutes", "|sandbox-browser-challenge-c-1"} {
		if !strings.Contains(got, want) {
			t.Errorf("email lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(strings.ToLower(got), "token") {
		t.Errorf("email mentions a token:\n%s", got)
	}
	want := map[string]string{"c-1": agentstore.BrowserChallengeSent, "c-2": agentstore.BrowserChallengeSkipped, "c-3": agentstore.BrowserChallengeSkipped}
	for id, o := range want {
		if challenges.finished[id] != o {
			t.Errorf("%s finished %q, want %q", id, challenges.finished[id], o)
		}
	}
	if strings.Join(outcomes, ",") != "sent,skipped,skipped" {
		t.Errorf("outcomes %v", outcomes)
	}
}

func TestAFailedEmailIsRetried(t *testing.T) {
	verified := time.Now()
	challenges := &fakeChallenges{finished: map[string]string{}, due: []agentstore.BrowserChallenge{
		{ID: "c-1", AccountID: "acct-1", SandboxID: "sbx-1", Provider: "arkose"}}}
	n := &sandboxchallengenotify.Notifier{Challenges: challenges,
		Accounts: fakeAccounts{"acct-1": {ID: "acct-1", Email: "a@example.com", EmailVerifiedAt: &verified}},
		Mail:     &fakeMail{fail: errors.New("smtp down")}}
	if err := n.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(challenges.retried) != 1 || len(challenges.finished) != 0 {
		t.Fatalf("retried %v finished %v", challenges.retried, challenges.finished)
	}
}
