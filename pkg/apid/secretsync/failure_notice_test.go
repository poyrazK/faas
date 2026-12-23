// adr: 20261218082208
package secretsync_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/secretsync"
	"github.com/onebox-faas/faas/pkg/mail"
	"github.com/onebox-faas/faas/pkg/state"
)

func (f *fixture) fail(t *testing.T, sync state.SecretSync, status string, at time.Time) {
	t.Helper()
	if _, err := f.host.mem.ClaimSecretSync(t.Context(), f.account.ID, sync.ID, "r", at, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := f.host.mem.RecordSecretSyncRun(t.Context(), state.SecretSyncRun{SyncID: sync.ID, LeaseOwner: "r", Status: status,
		ErrorCode: "provider_auth_failed", ChangedKeys: []string{}, At: at, NextRunAt: at.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
}

// A sync failing for 24 hours mails its owner once; a failed send is
// retried next pass; a recipient-less owner is not claimed.
func TestFailureNoticesMailOncePerFailure(t *testing.T) {
	f := newFixture(t, api.PlanPro)
	sync := f.create(t, false)
	var sent []mail.SecretSyncFailingNotice
	var sendErr error
	notices := &secretsync.FailureNotices{Host: f.host, Claims: f.host.mem, Now: func() time.Time { return f.now },
		Recipients: func(_ context.Context, owner string) ([]string, string, error) { return []string{owner}, "", nil },
		Send: func(_ context.Context, recipient string, n mail.SecretSyncFailingNotice) error {
			if recipient != f.account.ID {
				t.Fatalf("recipient = %s", recipient)
			}
			if sendErr != nil {
				return sendErr
			}
			sent = append(sent, n)
			return nil
		}}
	pass := func() {
		t.Helper()
		if err := notices.Pass(t.Context()); err != nil {
			t.Fatal(err)
		}
	}

	f.fail(t, sync, state.SecretSyncFailing, f.now.Add(-time.Hour))
	pass()
	if len(sent) != 0 {
		t.Fatalf("mailed after an hour: %+v", sent)
	}
	f.fail(t, sync, state.SecretSyncFailing, f.now.Add(-time.Minute)) // keeps failing_since
	f.now = f.now.Add(24 * time.Hour)
	sendErr = errors.New("mailer down")
	pass()
	sendErr = nil
	pass()
	pass()
	if len(sent) != 1 {
		t.Fatalf("sent = %d, want 1 after a retry", len(sent))
	}
	n := sent[0]
	if n.SyncID != sync.ID || n.Kind != "app" || n.Target != "shop" || n.Where != "default" || n.ErrorCode != "provider_auth_failed" ||
		n.Disabled || n.Since.IsZero() {
		t.Fatalf("notice = %+v", n)
	}
	if _, _, ok := mail.SecretSyncFailingBodyV1("one@example.net", n); !ok {
		t.Fatalf("the notice does not render: %+v", n)
	}

	// Disabled is a new state of the same failure: no second email until a
	// run succeeds.
	f.fail(t, sync, state.SecretSyncDisabled, f.now)
	pass()
	if len(sent) != 1 {
		t.Fatalf("sent = %d after disabling", len(sent))
	}

	notices.Enabled = func() bool { return false }
	f.fail(t, sync, state.SecretSyncActive, f.now)
	f.fail(t, sync, state.SecretSyncDisabled, f.now)
	pass()
	if len(sent) != 1 {
		t.Fatal("mailed while turned off")
	}
	notices.Enabled = nil
	pass()
	if len(sent) != 2 || !sent[1].Disabled {
		t.Fatalf("disabled after a recovery: %+v", sent)
	}

	f.fail(t, sync, state.SecretSyncActive, f.now)
	f.fail(t, sync, state.SecretSyncDisabled, f.now)
	notices.Recipients = func(context.Context, string) ([]string, string, error) { return nil, "", nil }
	pass()
	if got, _ := f.host.mem.GetSecretSync(t.Context(), f.account.ID, sync.ID); !got.FailureNotifiedAt.IsZero() {
		t.Fatal("claimed with no one to mail")
	}
}
