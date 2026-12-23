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
	bound     map[string][]string
	marked    []string
	listErr   error
	delivered map[string]bool
}

func (f *fakeChallenges) MarkSandboxBrowserChallengeChannelsNotified(_ context.Context, id string, delivered bool) error {
	f.marked = append(f.marked, id)
	if f.delivered == nil {
		f.delivered = map[string]bool{}
	}
	f.delivered[id] = delivered
	return nil
}

func (f *fakeChallenges) SandboxBrowserChallengeChannelIDs(_ context.Context, accountID string) ([]string, error) {
	return f.bound[accountID], f.listErr
}

type fakeChannels struct {
	all  map[string][]state.NotificationChannel
	sent []alertchannels.Message
	to   [][]string
	// off makes every send a no-op, as with channel delivery switched off;
	// refuse makes every channel refuse.
	off, refuse bool
}

func (f *fakeChannels) ListNotificationChannels(_ context.Context, accountID string) ([]state.NotificationChannel, error) {
	return f.all[accountID], nil
}

func (f *fakeChannels) SendToChannels(_ context.Context, chans []state.NotificationChannel, msg alertchannels.Message, _ time.Time) (int, int) {
	if f.off {
		return 0, 0
	}
	names := make([]string, 0, len(chans))
	for _, ch := range chans {
		names = append(names, ch.Name)
	}
	f.sent, f.to = append(f.sent, msg), append(f.to, names)
	if f.refuse {
		return len(chans), 0
	}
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

// A failed read of the bound channels retries the challenge instead of
// finishing it without them; channel delivery switched off records no send;
// channels that all refused do not count as telling anyone; and a channel
// that took it finishes the challenge as sent once the email runs out of
// attempts.
func TestChallengeChannelEdges(t *testing.T) {
	verified := time.Now()
	accounts := fakeAccounts{"acct-1": {ID: "acct-1", Email: "a@example.com", EmailVerifiedAt: &verified}, "acct-2": {ID: "acct-2"}}
	all := map[string][]state.NotificationChannel{"acct-1": {{ID: "ch-1", Name: "ops"}}, "acct-2": {{ID: "ch-2", Name: "ops2"}}}
	bound := map[string][]string{"acct-1": {"ch-1"}, "acct-2": {"ch-2"}}
	run := func(c agentstore.BrowserChallenge, ch *fakeChannels, listErr, mailErr error) (*fakeChallenges, *fakeMail) {
		t.Helper()
		challenges := &fakeChallenges{finished: map[string]string{}, bound: bound, listErr: listErr, due: []agentstore.BrowserChallenge{c}}
		mail := &fakeMail{fail: mailErr}
		n := &sandboxchallengenotify.Notifier{Challenges: challenges, Accounts: accounts, Mail: mail, ChannelList: ch, Channels: ch}
		if err := n.RunOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
		return challenges, mail
	}
	got, mail := run(agentstore.BrowserChallenge{ID: "c-1", AccountID: "acct-1"}, &fakeChannels{all: all}, errors.New("db blip"), nil)
	if len(got.retried) != 1 || len(got.finished) != 0 || len(mail.sent) != 0 {
		t.Errorf("listing failure: retried %v finished %v emails %d", got.retried, got.finished, len(mail.sent))
	}
	got, _ = run(agentstore.BrowserChallenge{ID: "c-2", AccountID: "acct-1"}, &fakeChannels{all: all, off: true}, nil, nil)
	if len(got.marked) != 0 || got.finished["c-2"] != agentstore.BrowserChallengeSent {
		t.Errorf("channels off: marked %v finished %v", got.marked, got.finished)
	}
	got, _ = run(agentstore.BrowserChallenge{ID: "c-3", AccountID: "acct-2"}, &fakeChannels{all: all, refuse: true}, nil, nil)
	if got.delivered["c-3"] || got.finished["c-3"] != agentstore.BrowserChallengeSkipped {
		t.Errorf("refused, no email: delivered %v finished %v", got.delivered, got.finished)
	}
	got, _ = run(agentstore.BrowserChallenge{ID: "c-4", AccountID: "acct-2", ChannelsNotified: true}, &fakeChannels{all: all}, nil, nil)
	if got.finished["c-4"] != agentstore.BrowserChallengeSkipped {
		t.Errorf("earlier send that no channel took: finished %v", got.finished)
	}
	got, _ = run(agentstore.BrowserChallenge{ID: "c-5", AccountID: "acct-1", Attempts: 4, ChannelsNotified: true, ChannelsDelivered: true},
		&fakeChannels{all: all}, nil, errors.New("smtp down"))
	if got.finished["c-5"] != agentstore.BrowserChallengeSent || len(got.retried) != 0 {
		t.Errorf("last email attempt after a channel took it: finished %v retried %v", got.finished, got.retried)
	}
	got, _ = run(agentstore.BrowserChallenge{ID: "c-6", AccountID: "acct-1", Attempts: 1, ChannelsNotified: true, ChannelsDelivered: true},
		&fakeChannels{all: all}, nil, errors.New("smtp down"))
	if len(got.retried) != 1 {
		t.Errorf("email failure with attempts left: retried %v finished %v", got.retried, got.finished)
	}
}

// Without a mail transport, a bound channel still tells a person.
func TestChallengesWithoutMail(t *testing.T) {
	verified := time.Now()
	ch := &fakeChannels{all: map[string][]state.NotificationChannel{"acct-1": {{ID: "ch-1", Name: "ops"}}}}
	challenges := &fakeChallenges{finished: map[string]string{}, bound: map[string][]string{"acct-1": {"ch-1"}},
		due: []agentstore.BrowserChallenge{{ID: "c-1", AccountID: "acct-1"}}}
	n := &sandboxchallengenotify.Notifier{Challenges: challenges, ChannelList: ch, Channels: ch,
		Accounts: fakeAccounts{"acct-1": {ID: "acct-1", Email: "a@example.com", EmailVerifiedAt: &verified}}}
	if err := n.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(ch.sent) != 1 || challenges.finished["c-1"] != agentstore.BrowserChallengeSent {
		t.Fatalf("sent %d, finished %v", len(ch.sent), challenges.finished)
	}
}

// adr: 20261124075005 amendment 27 §1 — a desktop agent's help request goes
// through the same pipeline with its own message: the reason as a fixed
// phrase, the site, and how to open the desktop's interactive view.
func TestDesktopHelpRequestsNameTheReasonAndTheDesktopView(t *testing.T) {
	verified := time.Now()
	challenges := &fakeChallenges{finished: map[string]string{}, bound: map[string][]string{"acct-1": {"ch-slack"}},
		due: []agentstore.BrowserChallenge{{ID: "h-1", AccountID: "acct-1", SandboxID: "sbx-1", Provider: "desktop",
			Kind: agentstore.ChallengeKindDesktopHelp, Reason: "verification_code", PageOrigin: "https://login.acme.com",
			CreatedAt: time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)}}}
	channels := &fakeChannels{all: map[string][]state.NotificationChannel{"acct-1": {{ID: "ch-slack", Name: "ops-slack"}}}}
	mail := &fakeMail{}
	n := &sandboxchallengenotify.Notifier{Challenges: challenges, Mail: mail, ChannelList: channels, Channels: channels,
		Accounts: fakeAccounts{"acct-1": {ID: "acct-1", Email: "a@example.com", EmailVerifiedAt: &verified}}}
	if err := n.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(mail.sent) != 1 || len(channels.sent) != 1 {
		t.Fatalf("emails %d, channel sends %d", len(mail.sent), len(channels.sent))
	}
	for _, text := range []string{mail.sent[0], channels.sent[0].Summary} {
		for _, want := range []string{"sbx-1", "a verification code", "https://login.acme.com", "gregale sandbox session watch sbx-1"} {
			if !strings.Contains(text, want) {
				t.Errorf("message lacks %q:\n%s", want, text)
			}
		}
		if strings.Contains(strings.ToLower(text), "captcha (") || strings.Contains(strings.ToLower(text), "token") {
			t.Errorf("message reads as a CAPTCHA or names a token:\n%s", text)
		}
	}
	if !strings.Contains(mail.sent[0], "|The agent on your sandbox desktop is asking for help|") {
		t.Errorf("subject: %s", mail.sent[0])
	}
}

// adr: 20261202083459 amendment 1 — a browser agent's help request names
// what it needs, the site and the browser's live view, never as a CAPTCHA.
func TestBrowserHelpRequestsNameTheReasonAndTheLiveView(t *testing.T) {
	verified := time.Now()
	challenges := &fakeChallenges{finished: map[string]string{}, bound: map[string][]string{"acct-1": {"ch-slack"}},
		due: []agentstore.BrowserChallenge{{ID: "h-1", AccountID: "acct-1", SandboxID: "sbx-1", Provider: "browser",
			Kind: agentstore.ChallengeKindBrowserHelp, Reason: "payment", PageOrigin: "https://shop.example",
			CreatedAt: time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)}}}
	channels := &fakeChannels{all: map[string][]state.NotificationChannel{"acct-1": {{ID: "ch-slack", Name: "ops-slack"}}}}
	mail := &fakeMail{}
	n := &sandboxchallengenotify.Notifier{Challenges: challenges, Mail: mail, ChannelList: channels, Channels: channels,
		Accounts: fakeAccounts{"acct-1": {ID: "acct-1", Email: "a@example.com", EmailVerifiedAt: &verified}}}
	if err := n.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(mail.sent) != 1 || len(channels.sent) != 1 {
		t.Fatalf("emails %d, channel sends %d", len(mail.sent), len(channels.sent))
	}
	for _, text := range []string{mail.sent[0], channels.sent[0].Summary} {
		for _, want := range []string{"sbx-1", "entering payment details", "https://shop.example", "gregale sandbox browser watch sbx-1 --control"} {
			if !strings.Contains(text, want) {
				t.Errorf("message lacks %q:\n%s", want, text)
			}
		}
		if strings.Contains(strings.ToLower(text), "captcha (") || strings.Contains(strings.ToLower(text), "token") {
			t.Errorf("message reads as a CAPTCHA or names a token:\n%s", text)
		}
	}
	if !strings.Contains(mail.sent[0], "|The agent using your sandbox browser is asking for help|") {
		t.Errorf("subject: %s", mail.sent[0])
	}
}
