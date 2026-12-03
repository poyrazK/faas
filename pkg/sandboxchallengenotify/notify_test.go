// adr: 20261202083459
package sandboxchallengenotify_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/sandboxchallengenotify"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type fakeChallenges struct {
	due      []agentstore.BrowserChallenge
	finished map[string]string
	retried  []string
	// bound is each account's CAPTCHA alert channel IDs; marked the
	// challenges sent to them.
	bound  map[string][]string
	marked []string
}

func (f *fakeChallenges) MarkSandboxBrowserChallengeChannelsNotified(_ context.Context, id string) error {
	f.marked = append(f.marked, id)
	return nil
}

func (f *fakeChallenges) SandboxBrowserChallengeChannelIDs(_ context.Context, accountID string) ([]string, error) {
	return f.bound[accountID], nil
}

type fakeChannels struct {
	all  map[string][]state.NotificationChannel
	sent []alertchannels.Message
	to   [][]string
}

func (f *fakeChannels) ListNotificationChannels(_ context.Context, accountID string) ([]state.NotificationChannel, error) {
	return f.all[accountID], nil
}

func (f *fakeChannels) SendToChannels(_ context.Context, chans []state.NotificationChannel, msg alertchannels.Message, _ time.Time) (int, int) {
	names := make([]string, 0, len(chans))
	for _, ch := range chans {
		names = append(names, ch.Name)
	}
	f.sent, f.to = append(f.sent, msg), append(f.to, names)
	return len(chans), len(chans)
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

// adr: 20261202083459 §3 — a challenge also goes to the channels its
// account bound, once: an email retry does not send it to them again, and
// an account without a verified email is still told through them.
func TestChallengesGoToBoundChannelsOnce(t *testing.T) {
	verified := time.Now()
	challenges := &fakeChallenges{finished: map[string]string{}, bound: map[string][]string{"acct-1": {"ch-slack"}, "acct-2": {"ch-mail"}},
		due: []agentstore.BrowserChallenge{
			{ID: "c-1", AccountID: "acct-1", SandboxID: "sbx-1", Provider: "cloudflare", PageOrigin: "https://shop.example"},
			{ID: "c-2", AccountID: "acct-2", SandboxID: "sbx-2", Provider: "recaptcha"},
			{ID: "c-3", AccountID: "acct-1", SandboxID: "sbx-3", Provider: "hcaptcha", ChannelsNotified: true},
		}}
	channels := &fakeChannels{all: map[string][]state.NotificationChannel{
		"acct-1": {{ID: "ch-slack", Name: "ops-slack"}, {ID: "ch-other", Name: "other"}},
		"acct-2": {{ID: "ch-mail", Name: "oncall"}},
	}}
	mail := &fakeMail{}
	n := &sandboxchallengenotify.Notifier{Challenges: challenges, Mail: mail, ChannelList: channels, Channels: channels,
		Accounts: fakeAccounts{"acct-1": {ID: "acct-1", Email: "a@example.com", EmailVerifiedAt: &verified}, "acct-2": {ID: "acct-2"}}}
	if err := n.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(channels.sent) != 2 || strings.Join(channels.to[0], ",") != "ops-slack" || strings.Join(channels.to[1], ",") != "oncall" {
		t.Fatalf("channel sends %v", channels.to)
	}
	msg := channels.sent[0]
	if !strings.Contains(msg.Summary, "gregale sandbox browser watch sbx-1 --control") || !strings.Contains(msg.Summary, "https://shop.example") ||
		strings.Contains(strings.ToLower(msg.Summary), "token") || msg.IdempotencyKey != "sandbox-browser-challenge-channel-c-1" {
		t.Fatalf("channel message %+v", msg)
	}
	if strings.Join(challenges.marked, ",") != "c-1,c-2" || len(mail.sent) != 2 {
		t.Fatalf("marked %v, emails %d", challenges.marked, len(mail.sent))
	}
	for id, want := range map[string]string{"c-1": agentstore.BrowserChallengeSent, "c-2": agentstore.BrowserChallengeSent, "c-3": agentstore.BrowserChallengeSent} {
		if challenges.finished[id] != want {
			t.Errorf("%s finished %q, want %q", id, challenges.finished[id], want)
		}
	}
}
