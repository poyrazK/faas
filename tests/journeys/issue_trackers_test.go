package journeys

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestIssueTrackers is the production gate for GitHub and Linear tickets in
// Gregale Issues (ADR-20261218081654). One app reports an exception, then:
//
//   - GitHub (GREGALE_E2E_GITHUB_REPO, the fixture repository the account's
//     Gregale GitHub App installation can see, and the gh CLI): the app is
//     bound to the repository, an existing GitHub issue is linked, a native
//     ticket is created, and closing that ticket on GitHub never resolves the
//     Gregale issue without a fixing deployment (ADR-1480).
//   - Linear (GREGALE_E2E_LINEAR_API_KEY, GREGALE_E2E_LINEAR_TEAM_ID and
//     GREGALE_E2E_LINEAR_WEBHOOK_SECRET for a Gregale-owned test workspace):
//     the app connects with the API key, creates a native Linear ticket,
//     accepts a signed provider callback once and refuses a forged one, and
//     disconnects.
//
// Each provider skips when its secrets are absent; the whole journey skips
// while issue-trackers is not released to the account. The Linear OAuth
// Connect flow needs a person in a browser and is checked by hand.
func TestIssueTrackers(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	hidden := hiddenCapabilities(t, tg)
	skipHidden(t, hidden, "issues")
	skipHidden(t, hidden, "issue-ingest")
	skipHidden(t, hidden, "issue-trackers")
	slug := tg.app(t, "issue-trackers")
	top := t
	s := newStory(t)

	var issueID string
	if !s.step("report_exception", func(t *testing.T) {
		dep := str(tg.deployVersion(t, slug, "v1"), "id")
		token, _ := issueToken(t, top, tg, slug, dep, "trackers")
		doc := issueIngestOK(t, tg.apiCall(http.MethodPost, "/v1/apps/"+slug+"/issue-events", issueEvent(t, "tracker journey "+tg.runID, 12), token))
		if issueID = str(doc, "issue_id"); issueID == "" {
			t.Fatalf("ingest answer: %s", compact(doc))
		}
	}) {
		return
	}
	t.Run("github", func(t *testing.T) { issueTrackersGitHub(t, tg, slug, issueID) })
	t.Run("linear", func(t *testing.T) { issueTrackersLinear(t, tg, slug, issueID) })
}

func issueTrackersGitHub(t *testing.T, tg *target, slug, issueID string) {
	repo := os.Getenv("GREGALE_E2E_GITHUB_REPO")
	if repo == "" {
		t.Skip("no fixture repository: set GREGALE_E2E_GITHUB_REPO")
	}
	if _, err := exec.LookPath("gh"); err != nil {
		t.Skip("the gh CLI is not installed")
	}
	s := newStory(t)
	var created []string
	t.Cleanup(func() {
		for _, url := range created {
			_ = exec.Command("gh", "issue", "close", url, "--comment", "closed by the Gregale tracker journey").Run()
		}
	})
	if !s.step("bind_repository", func(t *testing.T) {
		tg.ok(t, 2*time.Minute, "github", "link", slug, "--repo", repo, "--branch", "main")
	}) {
		return
	}
	s.check("link_existing_issue", func(t *testing.T) {
		out, err := exec.Command("gh", "issue", "create", "--repo", repo, "--title", "Gregale tracker journey "+tg.runID, "--body", "Linked by the Gregale tracker journey.").Output()
		if err != nil {
			t.Fatalf("gh issue create: %v", err)
		}
		url := strings.TrimSpace(string(out))
		created = append(created, url)
		tg.ok(t, time.Minute, "debug", "issue", "links", "save", "--app", slug, "--issue", issueID, "--url", url, "--title", "existing ticket")
		list := tg.ok(t, time.Minute, "debug", "issue", "links", "list", "--app", slug, "--issue", issueID).stdout
		// Gregale stores the repository in lower case, as GitHub compares it.
		if !strings.Contains(string(list), strings.ToLower(url)) {
			t.Fatalf("links list does not show %s: %s", url, list)
		}
	})
	var ticketURL, linkID string
	if !s.step("native_ticket", func(t *testing.T) {
		doc := object(t, tg.ok(t, 2*time.Minute, "debug", "issue", "tickets", "create", "--app", slug, "--issue", issueID,
			"--provider", "github", "--target", repo, "--title", "Gregale native ticket "+tg.runID, "--request-id", newUUID(t), "--native").stdout)
		ticketURL, linkID = str(doc, "ticket_url"), str(doc, "link_id")
		if ticketURL != "" {
			created = append(created, ticketURL)
		}
		if str(doc, "state") != "linked" || !strings.Contains(ticketURL, "github.com/"+strings.ToLower(repo)+"/issues/") || linkID == "" {
			t.Fatalf("native GitHub ticket: %s", compact(doc))
		}
	}) {
		return
	}
	s.check("closed_ticket_keeps_issue_open", func(t *testing.T) {
		if err := exec.Command("gh", "issue", "close", ticketURL).Run(); err != nil {
			t.Fatalf("gh issue close: %v", err)
		}
		// Without --deployment a pulled resolution is refused or held: only a
		// fixing deployment resolves a Gregale issue.
		tg.run(t, 2*time.Minute, "debug", "issue", "tickets", "sync", "--app", slug, "--issue", issueID,
			"--link", linkID, "--direction", "pull", "--native", "--apply")
		if state := str(issueDetail(t, tg, slug, issueID), "issue.state"); state != "open" {
			t.Fatalf("closing the GitHub ticket moved the issue to %q without a fixing deployment", state)
		}
		if err := exec.Command("gh", "issue", "reopen", ticketURL).Run(); err != nil {
			t.Fatalf("gh issue reopen: %v", err)
		}
	})
}

func issueTrackersLinear(t *testing.T, tg *target, slug, issueID string) {
	key, team, secret := os.Getenv("GREGALE_E2E_LINEAR_API_KEY"), os.Getenv("GREGALE_E2E_LINEAR_TEAM_ID"), os.Getenv("GREGALE_E2E_LINEAR_WEBHOOK_SECRET")
	if key == "" || team == "" || secret == "" {
		t.Skip("set GREGALE_E2E_LINEAR_API_KEY, GREGALE_E2E_LINEAR_TEAM_ID and GREGALE_E2E_LINEAR_WEBHOOK_SECRET for the Linear test workspace")
	}
	s := newStory(t)
	var workspace, callbackPath string
	if !s.step("connect", func(t *testing.T) {
		tg.ok(t, 2*time.Minute, "debug", "issue", "tickets", "linear-connection", "--app", slug, "--connect", "--team", team,
			"--token-env", "GREGALE_E2E_LINEAR_API_KEY", "--webhook-secret-env", "GREGALE_E2E_LINEAR_WEBHOOK_SECRET")
		doc := object(t, tg.ok(t, time.Minute, "debug", "issue", "tickets", "linear-connection", "--app", slug).stdout)
		workspace, callbackPath = str(doc, "workspace_id"), str(doc, "callback_path")
		if field(doc, "connected") != true || str(doc, "team_id") != team || workspace == "" || callbackPath == "" {
			t.Fatalf("Linear connection: %s", compact(doc))
		}
	}) {
		return
	}
	t.Cleanup(func() {
		tg.run(t, time.Minute, "debug", "issue", "tickets", "linear-connection", "--app", slug, "--disconnect")
	})
	var ticketID string
	if !s.step("native_ticket", func(t *testing.T) {
		doc := object(t, tg.ok(t, 2*time.Minute, "debug", "issue", "tickets", "create", "--app", slug, "--issue", issueID,
			"--provider", "linear", "--target", team, "--title", "Gregale native ticket "+tg.runID, "--request-id", newUUID(t), "--native").stdout)
		url := str(doc, "ticket_url")
		if str(doc, "state") != "linked" || !strings.Contains(url, "linear.app/") || str(doc, "link_id") == "" {
			t.Fatalf("native Linear ticket: %s", compact(doc))
		}
		ticketID = linearIssueID(t, key, url)
		t.Cleanup(func() { linearArchive(key, ticketID) })
	}) {
		return
	}
	body, _ := json.Marshal(map[string]any{"type": "Issue", "action": "update", "organizationId": workspace,
		"webhookTimestamp": time.Now().UnixMilli(), "data": map[string]any{"id": ticketID, "teamId": team}})
	callback := func(signature, delivery string) httpResult {
		return send(http.MethodPost, tg.api+callbackPath, map[string]string{"Content-Type": "application/json",
			"Linear-Signature": signature, "Linear-Delivery": delivery}, body)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	signed, delivery := hex.EncodeToString(mac.Sum(nil)), newUUID(t)
	s.check("callback_accepted_once", func(t *testing.T) {
		first := callback(signed, delivery)
		if first.status != http.StatusOK || str(jsonBody(t, first), "status") == "duplicate" {
			t.Fatalf("signed callback: %s", first)
		}
		if again := callback(signed, delivery); again.status != http.StatusOK || str(jsonBody(t, again), "status") != "duplicate" {
			t.Fatalf("a replayed delivery must answer duplicate: %s", again)
		}
	})
	s.check("forged_callback_refused", func(t *testing.T) {
		if res := callback(strings.Repeat("0", 64), newUUID(t)); res.status != http.StatusUnauthorized {
			t.Fatalf("a callback with a wrong signature must be refused 401: %s", res)
		}
	})
	s.check("disconnect", func(t *testing.T) {
		tg.ok(t, time.Minute, "debug", "issue", "tickets", "linear-connection", "--app", slug, "--disconnect")
		if doc := object(t, tg.ok(t, time.Minute, "debug", "issue", "tickets", "linear-connection", "--app", slug).stdout); field(doc, "connected") == true {
			t.Fatalf("still connected after disconnect: %s", compact(doc))
		}
	})
}

// linearIssueID resolves a Linear ticket URL (…/issue/ENG-123/…) to the
// ticket's UUID through Linear's GraphQL API with the test workspace key.
func linearIssueID(t *testing.T, key, url string) string {
	t.Helper()
	parts := strings.Split(url, "/")
	identifier := ""
	for i, p := range parts {
		if p == "issue" && i+1 < len(parts) {
			identifier = parts[i+1]
		}
	}
	if identifier == "" {
		t.Fatalf("no Linear identifier in %s", url)
	}
	doc := linearGraphQL(t, key, `query($id: String!) { issue(id: $id) { id } }`, map[string]any{"id": identifier})
	data, _ := field(doc, "data").(map[string]any)
	issue, _ := field(data, "issue").(map[string]any)
	id := str(issue, "id")
	if id == "" {
		t.Fatalf("Linear issue %s: %s", identifier, compact(doc))
	}
	return id
}

func linearArchive(key, id string) {
	body, _ := json.Marshal(map[string]any{"query": `mutation($id: String!) { issueArchive(id: $id) { success } }`, "variables": map[string]any{"id": id}})
	send(http.MethodPost, "https://api.linear.app/graphql", map[string]string{"Authorization": key, "Content-Type": "application/json"}, body)
}

func linearGraphQL(t *testing.T, key, query string, vars map[string]any) map[string]any {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"query": query, "variables": vars})
	res := send(http.MethodPost, "https://api.linear.app/graphql", map[string]string{"Authorization": key, "Content-Type": "application/json"}, body)
	if res.status != http.StatusOK {
		t.Fatalf("Linear GraphQL: %s", res)
	}
	return jsonBody(t, res)
}
