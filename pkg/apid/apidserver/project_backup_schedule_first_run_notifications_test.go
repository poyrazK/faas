package apidserver

import (
	"context"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/capgate"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/productcap"
	"github.com/onebox-faas/faas/pkg/state"
)

type backupFirstRunNoticeStore struct {
	state.ProjectBackupScheduleFirstRunNotificationStore
	notice state.ProjectBackupScheduleFirstRunNotice
}

func (s backupFirstRunNoticeStore) ReadProjectBackupScheduleFirstRunNotification(context.Context, state.ProjectBackupScheduleFirstRunNotificationDelivery) (state.ProjectBackupScheduleFirstRunNotice, error) {
	return s.notice, nil
}

type backupFirstRunRecordingMailer struct{ message Message }

func (m *backupFirstRunRecordingMailer) Send(_ context.Context, message Message) error {
	m.message = message
	return nil
}

func TestBackupFirstRunEmailPrefersOwnerWhoCanRecheck(t *testing.T) {
	const olderOwner = "11111111-1111-4111-8111-111111111111"
	const previewOwner = "22222222-2222-4222-8222-222222222222"
	const org = "33333333-3333-4333-8333-333333333333"
	catalog, err := productcap.Load()
	if err != nil {
		t.Fatal(err)
	}
	key, _ := platformflags.CapabilityFlag(nativePostgresOperationsCapability)
	enabled := true
	flags := platformflags.NewSet(map[string]platformflags.Definition{key: {
		Enabled: true, Rules: []platformflags.Rule{{ID: "preview", Accounts: []string{previewOwner}, Value: &enabled}},
	}})
	older := state.ProjectBackupAlertSubject{AccountID: olderOwner, Plan: "pro", OwnerEmail: "older@example.test"}
	preview := state.ProjectBackupAlertSubject{AccountID: previewOwner, Plan: "pro", OwnerEmail: "preview@example.test"}
	for _, tc := range []struct {
		name       string
		subjects   []state.ProjectBackupAlertSubject
		wantEmail  string
		wantStatus api.BackupScheduleFirstRunNotificationStatus
		wantLink   bool
	}{
		{"later owner has access", []state.ProjectBackupAlertSubject{older, preview}, preview.OwnerEmail, api.BackupScheduleNotificationSent, true},
		{"no owner has access", []state.ProjectBackupAlertSubject{older}, older.OwnerEmail, api.BackupScheduleNotificationSent, false},
		{"no verified owner", nil, "", api.BackupScheduleNotificationSkipped, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mailer := &backupFirstRunRecordingMailer{}
			server := &server{mailer: mailer, capGate: capgate.New(catalog, flags.Snapshot)}
			store := backupFirstRunNoticeStore{notice: state.ProjectBackupScheduleFirstRunNotice{
				OrganizationID: org, OrganizationSlug: "shop", Subjects: tc.subjects,
				Run: api.ProjectBackupScheduleFirstRun{Status: "delivery_failed", ErrorCode: "delivery_failed"},
			}}
			if got := server.deliverBackupScheduleFirstRunNotification(t.Context(), store, state.ProjectBackupScheduleFirstRunNotificationDelivery{Attempts: 1}); got != tc.wantStatus {
				t.Fatalf("delivery status = %q, want %q", got, tc.wantStatus)
			}
			message := mailer.message
			if tc.wantEmail == "" {
				if len(message.To) != 0 {
					t.Fatalf("unexpected recipient %v", message.To)
				}
				return
			}
			if len(message.To) != 1 || message.To[0] != tc.wantEmail || !strings.Contains(message.TextBody, "delivery_failed") {
				t.Fatalf("wrong email recipient or verdict: %+v", message)
			}
			if hasLink := strings.Contains(message.TextBody, "--check-plan"); hasLink != tc.wantLink {
				t.Fatalf("recheck command present = %t, want %t", hasLink, tc.wantLink)
			}
		})
	}
}
