// adr: 20261218081654 — native Slack for Issues follows the issue-slack
// capability, split from issue-trackers (GitHub and Linear).
package apidserver_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestIssueSlackFollowsItsOwnCapability(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	srv, acct := *e.S(), *e.Acct()
	if r := e.Do(t, http.MethodPost, "/v1/apps", api.CreateAppRequest{Slug: "slack-gate", RAMMB: 256}, nil); r.Code != http.StatusCreated {
		t.Fatalf("create app: %d %s", r.Code, r.Body)
	}
	app, err := (*srv.Store()).AppBySlug(context.Background(), "slack-gate")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	claim := state.IssueSlackClaim{AppID: app.ID, AccountID: acct.ID}
	if ok, err := srv.IssueSlackDeliveryReleased(ctx, claim); err != nil || !ok {
		t.Fatalf("without a capability gate every delivery is released: %v %v", ok, err)
	}
	if err := srv.InstallCapabilityGate(); err != nil {
		t.Fatal(err)
	}
	srv.SeedPlatformFlag(capabilityFlag(t, "issues"), platformflags.Definition{Enabled: true, Default: true})
	srv.SeedPlatformFlag(capabilityFlag(t, "issue-trackers"), platformflags.Definition{Enabled: true, Default: true})
	srv.SeedPlatformFlag(capabilityFlag(t, "issue-slack"), platformflags.Definition{Enabled: true, Default: false})

	if ok, err := srv.IssueSlackDeliveryReleased(ctx, claim); err != nil || ok {
		t.Fatalf("issue-trackers alone must not release Slack delivery: %v %v", ok, err)
	}
	for _, kind := range []string{"slack_destination", "slack_retry", "slack_routing", "slack_oauth_start", "slack_interactions", "application_slack"} {
		if code, body := srv.IssueSlackSettingRefused(kind, acct, app); code != http.StatusForbidden || !strings.Contains(body, api.CodeCapabilityNotReleased) {
			t.Fatalf("%s with issue-slack off = %d %s, want capability_not_released", kind, code, body)
		}
	}
	for _, kind := range []string{"escalation", "application_escalation", "application_reminders", ""} {
		if code, body := srv.IssueSlackSettingRefused(kind, acct, app); code != 0 {
			t.Fatalf("channel-neutral %q refused: %d %s", kind, code, body)
		}
	}

	srv.SeedPlatformFlag(capabilityFlag(t, "issue-slack"), platformflags.Definition{Enabled: true, Default: true})
	if ok, err := srv.IssueSlackDeliveryReleased(ctx, claim); err != nil || !ok {
		t.Fatalf("released issue-slack must deliver: %v %v", ok, err)
	}
	if code, _ := srv.IssueSlackSettingRefused("slack_destination", acct, app); code != 0 {
		t.Fatalf("released issue-slack refused a Slack setting: %d", code)
	}
	gone := state.IssueSlackClaim{AppID: uuid.NewString(), AccountID: acct.ID}
	if ok, err := srv.IssueSlackDeliveryReleased(ctx, gone); err != nil || ok {
		t.Fatalf("a deleted app's delivery must cancel: %v %v", ok, err)
	}
}
