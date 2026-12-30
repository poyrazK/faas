package alertchannels

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// adr: 20261020085706 — release approval notices render safely on every channel.

func requestedNotice() ReleaseNotice {
	return ReleaseNotice{Event: EventApprovalRequested, App: "shop", DeploymentID: "3f9c1e2a-0b7d-4c55-9e1a-2d6f8b4c7e10",
		Revision: 42, DeployedBy: "ana <@U123> & co", Commit: "a1b2c3d", Reason: "checkout fix", Stage: 1, TotalStages: 4,
		TrafficPercent: 5, Approvals: 1, Required: 2, ExpiresAt: "2026-10-21T09:00:00Z", Changes: "new code, 2 config keys",
		ReviewURL: "https://console.gregale.dev/dashboard/releases/3f9c1e2a-0b7d-4c55-9e1a-2d6f8b4c7e10/approval"}
}

func TestReleaseSlackPayloadButtonsAndEscaping(t *testing.T) {
	payload := SlackPayload(ReleaseMessage(requestedNotice(), time.Now()))
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	for _, want := range []string{"Approval needed: release v42 of shop", "Waiting for 1 more approval(s) (1 of 2) at 5% traffic, canary stage 1 of 4.",
		`"action_id":"release_approve"`, `"action_id":"release_reject"`, `"action_id":"release_review"`, "What changed: new code, 2 config keys",
		"approval?intent=approve", "approval?intent=reject", "ana \\u0026lt;@U123\\u0026gt; \\u0026amp; co"} {
		if !strings.Contains(body, want) {
			t.Fatalf("Slack payload lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "<@U123>") {
		t.Fatalf("customer text formed a Slack mention: %s", body)
	}

	approved := requestedNotice()
	approved.Event, approved.Actor, approved.Approvals = EventApprovalApproved, "bo@example.com", 2
	raw, _ = json.Marshal(SlackPayload(ReleaseMessage(approved, time.Now())))
	if body := string(raw); !strings.Contains(body, "Approved by bo@example.com (2 of 2)") || strings.Contains(body, "release_approve") ||
		!strings.Contains(body, "release_review") {
		t.Fatalf("approved payload = %s", body)
	}

	insecure := requestedNotice()
	insecure.ReviewURL = "http://console.gregale.dev/dashboard/releases/x/approval"
	raw, _ = json.Marshal(SlackPayload(ReleaseMessage(insecure, time.Now())))
	if strings.Contains(string(raw), `"actions"`) {
		t.Fatalf("a non-https review URL must not become a button: %s", raw)
	}
}

func TestReleaseEmailAndPagerDuty(t *testing.T) {
	subject, body := EmailContent(ReleaseMessage(requestedNotice(), time.Now()))
	if subject != "[Gregale] Approval needed: release v42 of shop" || !strings.Contains(body, "Approve: https://console.gregale.dev/") ||
		!strings.Contains(body, "signed in to the Gregale dashboard") || strings.Contains(body, "gregale approvals approve") {
		t.Fatalf("email = %q\n%s", subject, body)
	}
	rejected := requestedNotice()
	rejected.Event, rejected.Actor, rejected.Comment = EventApprovalRejected, "cy@example.com", "latency is up"
	if subject, body := EmailContent(ReleaseMessage(rejected, time.Now())); !strings.HasPrefix(subject, "[Gregale] Rejected:") ||
		!strings.Contains(body, "Comment: latency is up") || strings.Contains(body, "Approve:") {
		t.Fatalf("rejected email = %q\n%s", subject, body)
	}
	s := &Sender{}
	err := s.Send(context.Background(), Target{Kind: KindPagerDuty, RoutingKey: strings.Repeat("a", 32), Region: RegionUS}, ReleaseMessage(requestedNotice(), time.Now()))
	if !errors.Is(err, ErrReleaseNoticeKind) {
		t.Fatalf("PagerDuty send err = %v, want ErrReleaseNoticeKind", err)
	}
}

// adr: 20261021152201 — scheduled release outcomes render with a Review
// button only.
func TestScheduleNotices(t *testing.T) {
	notice := ReleaseNotice{Event: EventScheduleBlocked, App: "shop", DeploymentID: "d42", Revision: 42,
		ReleaseAt: "2026-10-22T02:00:00Z", Rollout: "safe canary", Detail: "Production releases of shop are frozen",
		ReviewURL: "https://console.gregale.dev/dashboard/releases/d42/approval"}
	raw, err := json.Marshal(SlackPayload(ReleaseMessage(notice, time.Now())))
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	for _, want := range []string{"Did not start: scheduled release v42 of shop", "did not start: Production releases of shop are frozen.",
		"Schedule it again, or promote it by hand.", `"action_id":"release_review"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("blocked payload lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "release_approve") {
		t.Fatalf("a schedule notice offered an approval: %s", body)
	}
	notice.Event, notice.Detail = EventScheduleStarted, ""
	subject, text := EmailContent(ReleaseMessage(notice, time.Now()))
	if subject != "[Gregale] Started: scheduled release v42 of shop" || !strings.Contains(text, "Its rollout started at 2026-10-22T02:00:00Z: safe canary.") ||
		!strings.Contains(text, "this scheduled release notifies this address") || strings.Contains(text, "approvals approve") {
		t.Fatalf("started email = %q\n%s", subject, text)
	}
}

func TestReleaseNoticeForCacheRefreshFailure(t *testing.T) {
	notice := ReleaseNotice{
		Event: EventCacheRefreshFailed, App: "shop", DeploymentID: "deployment-42",
		Reason: "response_ineligible", FailedPath: "/api/plans",
		CachePaths: []string{"/api/pricing", "/api/plans"},
		ReviewURL:  "https://console.gregale.dev/dashboard/apps/shop/releases/deployment-42?cacheReceipt=refresh-1#production-cache-refresh",
	}
	message := ReleaseMessage(notice, time.Now())
	subject, email := EmailContent(message)
	if subject != "[Gregale] Production cache refresh failed for shop" {
		t.Fatalf("email subject = %q", subject)
	}
	slack, err := json.Marshal(SlackPayload(message))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"deployment-42", "Failed route /api/plans", "/api/pricing", "complete cacheable response", notice.ReviewURL} {
		if !strings.Contains(email, want) || !strings.Contains(string(slack), want) {
			t.Fatalf("Slack or email does not show %q", want)
		}
	}
	if strings.Contains(string(slack), "release_approve") || strings.Contains(email, "approval policy") {
		t.Fatal("cache refresh notice used release approval content")
	}
}

func TestReleaseNoticeForCanaryCacheHold(t *testing.T) {
	notice := ReleaseNotice{
		Event: EventCanaryCacheHeld, App: "shop", DeploymentID: "deployment-42", Revision: 42,
		TrafficPercent: 50, Detail: "GET /api/pricing returned an ineligible response.",
		ReviewURL: "https://console.gregale.dev/dashboard/apps/shop/releases/deployment-42?panel=rollout#rollout-now",
	}
	message := ReleaseMessage(notice, time.Now())
	subject, email := EmailContent(message)
	if subject != "[Gregale] Cache preparation held release v42 of shop" {
		t.Fatalf("email subject = %q", subject)
	}
	slack, err := json.Marshal(SlackPayload(message))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"50% of traffic", "GET /api/pricing", "choose regular refresh", notice.ReviewURL} {
		if !strings.Contains(email, want) || !strings.Contains(string(slack), want) {
			t.Fatalf("Slack or email does not show %q", want)
		}
	}
}

// adr: 20261229180000
func TestReleaseNotesMessage(t *testing.T) {
	n := ReleaseNotice{Event: EventReleaseNotes, App: "shop", DeploymentID: "3f9c1e2a", Revision: 42, Changes: "new code", DeployedBy: "ana",
		ReviewURL: "https://console.gregale.dev/dashboard/apps/shop/releases/3f9c1e2a",
		Notes: &ReleaseNoticeNotes{Items: []string{"#12 Gift cards <!channel> (ada)"}, More: 3, Removed: 1, Summary: "Buy gift cards.",
			CompareURL: "https://github.com/acme/shop/compare/a...b"}}
	raw, err := json.Marshal(SlackPayload(ReleaseMessage(n, time.Now())))
	if err != nil {
		t.Fatal(err)
	}
	subject, body := releaseEmailContent(n)
	if subject != "[Gregale] Released: v42 of shop" {
		t.Errorf("subject = %q", subject)
	}
	for _, want := range []string{"#12 Gift cards", "and 3 more", "1 commit(s) of the earlier release", "Buy gift cards. (written by AI", "What changed: new code", "compare/a...b"} {
		if !strings.Contains(string(raw), want) || !strings.Contains(body, want) {
			t.Errorf("a message lacks %q:\n%s\n%s", want, raw, body)
		}
	}
	if strings.Contains(string(raw), "<!channel>") || strings.Contains(string(raw), "Approve") || !strings.Contains(body, "gregale release notes-delivery --app shop") {
		t.Errorf("unexpected text:\n%s\n%s", raw, body)
	}
	n.Notes.Items = []string{strings.Repeat("&", 3000)}
	block := SlackPayload(ReleaseMessage(n, time.Now()))["blocks"].([]map[string]any)[0]["text"].(map[string]any)["text"].(string)
	if len(block) > 3000 {
		t.Errorf("a section of %d bytes is over Slack's limit", len(block))
	}
	if !strings.Contains(block, "and 4 more") || !strings.Contains(block, "Buy gift cards.") || !strings.HasSuffix(block, "compare/a...b") {
		t.Errorf("a long message lost its last lines:\n%s", block)
	}
	if len(n.Notes.Items) != 1 || n.Notes.More != 3 {
		t.Errorf("the notice was changed: %+v", n.Notes)
	}
	n.Changes = strings.Repeat("&", 3000)
	block = SlackPayload(ReleaseMessage(n, time.Now()))["blocks"].([]map[string]any)[0]["text"].(map[string]any)["text"].(string)
	if len(block) > 3000 || !strings.HasSuffix(block, "&amp;") {
		t.Errorf("a section of %d bytes ends in %q", len(block), block[len(block)-10:])
	}
}
