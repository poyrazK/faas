package apidserver_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apid/secretrotation"
	"github.com/onebox-faas/faas/pkg/mail"
	"github.com/onebox-faas/faas/pkg/state"
)

// With the internal mail outbox off (production), the weekly secret rotation
// digest goes through the platform mailer once per owner, recipient and week
// (ADR-20261205144951 amendment 2026-12-10); a failed send is retried.
func TestSecretRotationDigestMailsThroughPlatformMailer(t *testing.T) {
	ctx := t.Context()
	week := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	notice := func(owner string, week time.Time) secretrotation.DigestNotice {
		return secretrotation.DigestNotice{OwnerAccountID: owner, WeekStart: week, RecordedAt: week.Add(time.Hour),
			Digest: mail.SecretRotationDueDigest{Overdue: 1, Items: []mail.SecretRotationDueItem{
				{Kind: "app", Target: "api", Where: "production", Key: "STRIPE_KEY", Overdue: true, OverdueDays: 3, DueDate: "2026-12-04"}}}}
	}
	for _, tc := range []struct {
		name      string
		status    state.AccountStatus
		sendErr   bool
		wantSends []int // sends after each of two passes
	}{
		{name: "active account mailed once a week", status: state.AccountActive, wantSends: []int{1, 1}},
		{name: "failed send retried next pass", status: state.AccountActive, sendErr: true, wantSends: []int{1, 2}},
		{name: "deleting account not mailed", status: state.AccountDeletedPending, wantSends: []int{0, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := state.NewMemStore()
			acct, err := store.CreateAccount(ctx, "owner@example.com", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.UpdateAccountStatus(ctx, acct.ID, tc.status); err != nil {
				t.Fatal(err)
			}
			srv, mailer := apidserver.DigestMailHarness(store)
			if tc.sendErr {
				mailer.SetSendErr(errors.New("provider down"))
			}
			for pass, want := range tc.wantSends {
				err := srv.NoticeSecretRotationDue(ctx, acct.ID, notice(acct.ID, week))
				if tc.sendErr != (err != nil) {
					t.Fatalf("pass %d: err = %v, want error %v", pass, err, tc.sendErr)
				}
				if got := len(mailer.Snapshot()); got != want {
					t.Fatalf("pass %d: %d sends, want %d", pass, got, want)
				}
			}
			sends := mailer.Snapshot()
			if len(sends) == 0 {
				return
			}
			msg := sends[0]
			if len(msg.To) != 1 || msg.To[0] != "owner@example.com" || !strings.Contains(msg.TextBody, "STRIPE_KEY") ||
				!strings.HasPrefix(msg.MessageID, "secret_rotation_due:") {
				t.Fatalf("digest = %+v", msg)
			}
			if sends[len(sends)-1].MessageID != msg.MessageID {
				t.Fatalf("retry changed the idempotency key")
			}
		})
	}
	t.Run("next week mails again", func(t *testing.T) {
		store := state.NewMemStore()
		acct, err := store.CreateAccount(ctx, "owner@example.com", api.PlanPro)
		if err != nil {
			t.Fatal(err)
		}
		srv, mailer := apidserver.DigestMailHarness(store)
		for _, w := range []time.Time{week, week.AddDate(0, 0, 7)} {
			if err := srv.NoticeSecretRotationDue(ctx, acct.ID, notice(acct.ID, w)); err != nil {
				t.Fatal(err)
			}
		}
		if sends := mailer.Snapshot(); len(sends) != 2 || sends[0].MessageID == sends[1].MessageID {
			t.Fatalf("two weeks sent %d digests", len(sends))
		}
	})
}
