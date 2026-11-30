// adr: 20261129120000
package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

// An invitation mails the invitee a sign-in link to the invitation page,
// unless the inviter asks not to; the token comes back either way.
func TestOrgInvitationIsEmailed(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	mailer := &apidserver.RecordingMailer{}
	*(*e.S()).Mailer() = mailer
	org := apidserver.SeedSharedOrgWithOwner(t, e, "invite-mail", "Invite Mail Co", api.PlanPro)
	path := "/v1/orgs/" + org.Slug + "/members"

	rec := e.Do(t, http.MethodPost, path, api.InviteMemberRequest{Email: "new-dev@team.example", Role: "developer"}, nil)
	var got api.OrgInvitationWithToken
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
		t.Fatalf("invite = %d %s, want 201", rec.Code, rec.Body)
	}
	if !got.Emailed || got.Token == "" {
		t.Fatalf("invite response = %+v, want emailed with a token", got)
	}
	msg := waitForMailTo(t, mailer, "new-dev@team.example")
	if !strings.Contains(msg.Subject, "Invite Mail Co") {
		t.Errorf("subject = %q, want the organization's name", msg.Subject)
	}
	wantLink := "/login?next=" + url.QueryEscape("/dashboard/invitations/"+got.Token)
	if !strings.Contains(msg.TextBody, wantLink) || !strings.Contains(msg.TextBody, "developer") {
		t.Errorf("body = %q, want the sign-in link %q and the role", msg.TextBody, wantLink)
	}

	noMail := false
	rec = e.Do(t, http.MethodPost, path, api.InviteMemberRequest{Email: "quiet@team.example", Role: "viewer", SendEmail: &noMail}, nil)
	got = api.OrgInvitationWithToken{}
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.Emailed || got.Token == "" {
		t.Fatalf("invite with send_email=false = %d %s, want 201 unmailed with a token", rec.Code, rec.Body)
	}
	time.Sleep(50 * time.Millisecond)
	for _, m := range mailer.Snapshot() {
		if len(m.To) > 0 && m.To[0] == "quiet@team.example" {
			t.Fatalf("send_email=false still mailed %q", m.Subject)
		}
	}
}

func waitForMailTo(t *testing.T, mailer *apidserver.RecordingMailer, to string) apidserver.Message {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, m := range mailer.Snapshot() {
			if len(m.To) > 0 && m.To[0] == to {
				return m
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no mail to %s", to)
	return apidserver.Message{}
}
