// adr: 20261205144951 — each weekly secret rotation digest is mailed at most
// once per owner, recipient and week, from an encrypted snapshot.
package mailoutbox

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/internalmail"
	"github.com/onebox-faas/faas/pkg/mail"
)

func secretRotationDueFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	_, path := verificationIdentity(t)
	f.env[internalmail.SecretRotationDueOutboxEnableEnv], f.env[VerificationIdentityEnv] = "1", path
	if err := f.service.ConfigureSecretRotationDue(t.Context(), func(k string) string { return f.env[k] }); err != nil {
		t.Fatal(err)
	}
	f.service.secretRotationDue.sender = f.sender
	return f
}

func secretRotationDueNotice(owner string, recordedAt time.Time) SecretRotationDueNotice {
	return SecretRotationDueNotice{OwnerAccountID: owner, WeekStart: time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC), RecordedAt: recordedAt,
		Digest: mail.SecretRotationDueDigest{Overdue: 1, DueSoon: 1, Items: []mail.SecretRotationDueItem{
			{Kind: "app", Target: "api", Where: "default", Key: "STRIPE_KEY", Overdue: true, OverdueDays: 12, DueDate: "2026-11-23"},
			{Kind: "group", Target: "stripe-live", Key: "WEBHOOK_SECRET", DueDate: "2026-12-09"},
		}}}
}

func secretRotationDueIntents(t *testing.T, f *fixture) []string {
	t.Helper()
	rows, err := f.pool.Query(t.Context(), "SELECT id::text FROM platform_mail_producer_outbox WHERE template='secret_rotation_due' ORDER BY created_at")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

func TestSecretRotationDueDisabledReadsOnlyOwnGate(t *testing.T) {
	var service *Service
	for _, value := range []string{"", "0", "true", " 1"} {
		if err := service.ConfigureSecretRotationDue(t.Context(), func(k string) string {
			if k != internalmail.SecretRotationDueOutboxEnableEnv {
				t.Fatal("disabled config read", k)
			}
			return value
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := service.NoticeSecretRotationDue(t.Context(), uuid.NewString(), SecretRotationDueNotice{}); !errors.Is(err, internalmail.ErrDisabled) {
		t.Fatal(err)
	}
}

// fit keeps the sealed payload under the cipher bound by naming fewer keys.
func TestSecretRotationDuePayloadFits(t *testing.T) {
	p := secretRotationDuePayload{Overdue: 40, RecordedAt: time.Now()}
	for i := range 40 {
		p.Items = append(p.Items, mail.SecretRotationDueItem{Kind: "app", Target: strings.Repeat("a", 60) + fmt.Sprint(i%10), Where: "default",
			Key: "K" + strings.Repeat("X", 120), Overdue: true, OverdueDays: 3, DueDate: "2026-11-01"})
	}
	p.fit()
	if len(p.Items) == 0 || len(p.Items) == 40 {
		t.Fatalf("fit kept %d items", len(p.Items))
	}
	if _, body, ok := mail.SecretRotationDueBodyV1("one@example.net", p.digest()); !ok || !strings.Contains(body, fmt.Sprintf("and %d more", 40-len(p.Items))) {
		t.Fatalf("trimmed digest did not render its remainder: %v", ok)
	}
}

func TestPGSecretRotationDueQueuesOncePerWeekAndDeliversTheSnapshot(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	f := secretRotationDueFixture(t)
	id := account(t, f)
	notice := secretRotationDueNotice(id, now.Add(-time.Minute))
	for range 2 {
		if err := f.service.NoticeSecretRotationDue(t.Context(), id, notice); err != nil {
			t.Fatal(err)
		}
	}
	intents := secretRotationDueIntents(t, f)
	if len(intents) != 1 {
		t.Fatalf("intents %v; want one for a repeated digest", intents)
	}
	r := row(t, f, intents[0])
	if want := now.Add(-time.Minute + api.InternalMailSecretRotationDueTTL); !r.ExpiresAt.Time.Equal(want) || strings.Contains(string(r.SealedSecurityAlert), "STRIPE_KEY") {
		t.Fatalf("intent expires %v, want %v, or stored the snapshot unsealed", r.ExpiresAt.Time, want)
	}
	next := notice
	next.WeekStart = notice.WeekStart.AddDate(0, 0, 7)
	if err := f.service.NoticeSecretRotationDue(t.Context(), id, next); err != nil {
		t.Fatal(err)
	}
	if got := secretRotationDueIntents(t, f); len(got) != 2 {
		t.Fatalf("intents %v; want a second one for the next week", got)
	}
	if err := f.service.DeliverOne(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(f.sender.calls) != 1 {
		after := row(t, f, intents[0])
		t.Fatalf("sent %d messages; intent %s %s", len(f.sender.calls), after.State, after.Code)
	}
	message := f.sender.calls[0].message
	if !strings.HasPrefix(message.MessageID, "secret-rotation-due:") || message.Subject != "1 secret overdue for rotation, 1 due soon" ||
		!strings.Contains(message.TextBody, "- STRIPE_KEY in app api (default): overdue by 12 days") || message.To[0] != "one@example.net" {
		t.Fatalf("message %+v lost the snapshot", message)
	}
}

func TestPGSecretRotationDueSkipsWhatItMustNotMail(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, tc := range []struct {
		name       string
		recordedAt time.Time
		setup      string
		noAccount  bool
	}{
		{name: "older than the email's lifetime", recordedAt: now.Add(-api.InternalMailSecretRotationDueTTL - time.Minute)},
		{name: "inactive account", recordedAt: now, setup: "UPDATE accounts SET status='deleted_pending' WHERE id=$1"},
		{name: "account being deleted", recordedAt: now, setup: "UPDATE accounts SET deletion_requested_at=now() WHERE id=$1"},
		{name: "account gone", recordedAt: now, noAccount: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := secretRotationDueFixture(t)
			id := uuid.NewString()
			if !tc.noAccount {
				id = account(t, f)
			}
			if tc.setup != "" {
				if _, err := f.pool.Exec(t.Context(), tc.setup, id); err != nil {
					t.Fatal(err)
				}
			}
			if err := f.service.NoticeSecretRotationDue(t.Context(), id, secretRotationDueNotice(id, tc.recordedAt)); err != nil {
				t.Fatal(err)
			}
			if intents := secretRotationDueIntents(t, f); len(intents) != 0 {
				t.Fatalf("queued %v", intents)
			}
		})
	}
}
