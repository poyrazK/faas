package agents_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

// adr: 20261202083459 amendment 1 — a browser agent's help request asks a
// person once per interval, under the session's lease; a CAPTCHA alert and a
// request about a CAPTCHA are one ask, and one about anything else is not.
func TestRecordSandboxBrowserHelp(t *testing.T) {
	pool, s := agentdFixture(t)
	session := func() string {
		t.Helper()
		sb := admitSandbox(t, s, agents.SandboxAdmission{NetworkMode: "web", Browser: true})
		if _, err := pool.Exec(context.Background(), `UPDATE sandbox_sessions SET state='starting',
			lease_token='test', lease_expires_at=now()+interval '1 minute' WHERE id=$1`, sb.ID); err != nil {
			t.Fatal(err)
		}
		return sb.ID
	}
	ctx := context.Background()
	const every = 15 * time.Minute
	help := func(id, token, reason string) bool {
		t.Helper()
		asked, err := s.RecordSandboxBrowserHelp(ctx, id, token, reason, "https://shop.example", every)
		if err != nil {
			t.Fatal(err)
		}
		return asked
	}
	captcha := func(id string) bool {
		t.Helper()
		asked, err := s.RecordSandboxBrowserChallenge(ctx, id, "test", "hcaptcha", "https://shop.example", every)
		if err != nil {
			t.Fatal(err)
		}
		return asked
	}

	first := session()
	if help(first, "stale", "payment") {
		t.Fatal("asked under another lease")
	}
	if !help(first, "test", "payment") || help(first, "test", "sign_in") {
		t.Fatal("a session asks once per interval")
	}
	if !captcha(first) {
		t.Fatal("a payment request held back a CAPTCHA alert")
	}
	second := session()
	if !captcha(second) || help(second, "test", "captcha") {
		t.Fatal("a request about an alerted CAPTCHA asked again")
	}
	if !help(second, "test", "payment") {
		t.Fatal("a CAPTCHA alert held back a payment request")
	}
	third := session()
	if !help(third, "test", "captcha") || captcha(third) {
		t.Fatal("a CAPTCHA alert followed a request about it")
	}

	due, err := s.ClaimSandboxBrowserChallenges(ctx, 10, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range due {
		found = found || c.SandboxID == first && c.Kind == agents.ChallengeKindBrowserHelp && c.Reason == "payment" &&
			c.PageOrigin == "https://shop.example" && c.AccountID == account
	}
	if len(due) != 5 || !found {
		t.Fatalf("claimed %+v", due)
	}
}
