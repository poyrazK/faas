package journeys

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// customerOutreachRef is a stable customer, so repeated runs reuse it. It is
// in no Auth organization, so it can never be mailed.
const customerOutreachRef = "e2e-customer-outreach"

const outreachAPI = "/v1/account/customer-outreach"

// TestCustomerOutreach is the outreach email journey (ADR-20261224150000):
// the owner sets the text of an email, is refused a text or a key that could
// not work, stops and allows a customer's emails and sees that in the
// customer's overview, and a forged stop link stops nothing.
//
// It never turns a trigger on, and changes the text only of one that is off
// and has the built-in text, so it mails nobody and leaves the account's own
// outreach alone. Only approved_draft_is_sent sends an email: the draft the
// operator names in GREGALE_E2E_OUTREACH_MESSAGE. The journey skips while
// customer-outreach is not released to the account.
func TestCustomerOutreach(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	hidden := hiddenCapabilities(t, tg)
	skipHidden(t, hidden, "customer-360")
	skipHidden(t, hidden, "customer-outreach")
	j := &customerOutreachJourney{tg: tg}
	s := newStory(t)
	if !s.step("settings_list_every_trigger", j.settings) {
		return
	}
	s.check("own_text_is_kept_and_reset", j.ownText)
	s.check("unusable_text_is_refused", j.badText)
	s.check("key_needs_a_linked_auth_app", j.unlinkedKey)
	s.check("messages_filter_by_status", j.messages)
	s.check("forged_stop_link_is_refused", j.forgedStop)
	if s.step("customer_exists", j.customer) {
		s.check("owner_stops_and_allows_emails", j.stopAndAllow)
	}
	s.check("approved_draft_is_sent", j.approve)
}

type customerOutreachJourney struct {
	tg     *target
	tenant string
	// idle is a trigger that is off with the built-in text; empty when the
	// account uses all of them.
	idle string
}

func (j *customerOutreachJourney) get(t *testing.T) map[string]map[string]any {
	t.Helper()
	doc := object(t, j.tg.ok(t, time.Minute, "api", "tenant", "outreach", "get").stdout)
	out := map[string]map[string]any{}
	for _, trigger := range issueObjects(field(doc, "triggers")) {
		out[str(trigger, "trigger")] = trigger
	}
	return out
}

func (j *customerOutreachJourney) settings(t *testing.T) {
	got := j.get(t)
	for _, name := range []string{"trial_ending", "statement_overdue", "upgrade", "health_drop"} {
		trigger, ok := got[name]
		if !ok {
			t.Fatalf("outreach get lacks %s: %s", name, compact(got))
		}
		if str(trigger, "default_title") == "" || str(trigger, "default_body") == "" {
			t.Errorf("%s has no built-in text: %s", name, compact(trigger))
		}
		if j.idle == "" && str(trigger, "mode") == "off" && str(trigger, "title") == "" && str(trigger, "body") == "" {
			j.idle = name
		}
	}
}

// ownText: the text is stored without turning the trigger on.
func (j *customerOutreachJourney) ownText(t *testing.T) {
	if j.idle == "" {
		t.Skip("the account uses every outreach trigger; the journey does not change its texts")
	}
	file := filepath.Join(t.TempDir(), "body.txt")
	if err := os.WriteFile(file, []byte("Hello {{customer}},\n\nThis is a test.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	reset := func() cliResult {
		return j.tg.run(t, time.Minute, "api", "tenant", "outreach", "set", "--trigger", j.idle, "--default-text")
	}
	t.Cleanup(func() {
		if res := reset(); res.exit != 0 {
			t.Errorf("could not restore the built-in text of %s: %s", j.idle, res.problem())
		}
	})
	j.tg.ok(t, time.Minute, "api", "tenant", "outreach", "set", "--trigger", j.idle, "--title", "E2E outreach", "--body-file", file)
	got := j.get(t)[j.idle]
	if str(got, "mode") != "off" || str(got, "title") != "E2E outreach" || str(got, "body") != "Hello {{customer}},\n\nThis is a test." {
		t.Fatalf("stored %s = %s", j.idle, compact(got))
	}
	if res := reset(); res.exit != 0 {
		t.Fatalf("--default-text: %s", res.problem())
	}
	if got = j.get(t)[j.idle]; str(got, "mode") != "off" || str(got, "title") != "" || str(got, "body") != "" {
		t.Fatalf("after --default-text %s = %s", j.idle, compact(got))
	}
}

// badText: no trigger has the variable, so nothing is saved.
func (j *customerOutreachJourney) badText(t *testing.T) {
	res := j.tg.run(t, time.Minute, "api", "tenant", "outreach", "set", "--trigger", "health_drop", "--title", "Hi {{nobody}}")
	if res.exit == 0 {
		t.Cleanup(func() {
			j.tg.run(t, time.Minute, "api", "tenant", "outreach", "set", "--trigger", "health_drop", "--default-text")
		})
		t.Fatalf("a text with an unknown variable was saved: %s", res.stdout)
	}
	if !strings.Contains(res.problem(), "{{nobody}} is not available here") {
		t.Fatalf("the refusal does not name the variable: %s", res.problem())
	}
}

// unlinkedKey: the shared probe app is no Auth app, so its key would never
// be used. The key is made up.
func (j *customerOutreachJourney) unlinkedKey(t *testing.T) {
	slug, _ := j.tg.sharedProbe(t)
	res := j.tg.apiCall(http.MethodPut, outreachAPI+"/keys/"+slug, map[string]any{"key": "not-a-real-key"}, j.tg.token)
	if res.status != http.StatusConflict {
		t.Fatalf("a key for an app that is not linked: %s, want 409", res)
	}
	if res := j.tg.run(t, time.Minute, "api", "tenant", "outreach", "disconnect", "--app", slug); res.exit == 0 {
		t.Fatalf("the refused key was stored: %s", res.stdout)
	}
}

func (j *customerOutreachJourney) messages(t *testing.T) {
	doc := object(t, j.tg.ok(t, time.Minute, "api", "tenant", "outreach", "list", "--status", "draft", "--limit", "5").stdout)
	if _, ok := field(doc, "messages").([]any); !ok {
		t.Fatalf("outreach list has no messages list: %s", compact(doc))
	}
	for _, m := range issueObjects(field(doc, "messages")) {
		if str(m, "status") != "draft" || str(m, "customer") == "" {
			t.Errorf("listed as a draft: %s", compact(m))
		}
	}
	if res := j.tg.apiCall(http.MethodGet, outreachAPI+"/messages?status=open", nil, j.tg.token); res.status != http.StatusBadRequest {
		t.Fatalf("an unknown status: %s, want 400", res)
	}
}

// forgedStop: the page needs no login, and a made-up link stops nothing.
func (j *customerOutreachJourney) forgedStop(t *testing.T) {
	link := j.tg.api + "/v1/customer-outreach/stop?t=" + strings.Repeat("A", 43)
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		if res := fetch(method, link, nil); res.status != http.StatusNotFound || !strings.Contains(string(res.body), "Link not valid") {
			t.Errorf("%s with a forged link: %s, want 404 Link not valid", method, res)
		}
	}
}

func (j *customerOutreachJourney) customer(t *testing.T) {
	doc := object(t, j.tg.ok(t, time.Minute, "api", "tenant", "add", "--external-ref", customerOutreachRef, "--name", "E2E customer outreach").stdout)
	if j.tenant = str(doc, "id"); j.tenant == "" {
		t.Fatalf("tenant add printed no id: %s", compact(doc))
	}
}

func (j *customerOutreachJourney) overview(t *testing.T) map[string]any {
	t.Helper()
	doc := object(t, j.tg.ok(t, time.Minute, "api", "tenant", "overview", "--id", j.tenant).stdout)
	part, ok := field(doc, "outreach").(map[string]any)
	if !ok {
		t.Fatalf("the overview has no outreach part: %s", compact(doc))
	}
	return part
}

func (j *customerOutreachJourney) stopAndAllow(t *testing.T) {
	allow := []string{"api", "tenant", "outreach", "allow", "--id", j.tenant}
	j.tg.ok(t, time.Minute, allow...) // an earlier run may have stopped in between
	if part := j.overview(t); str(part, "stopped_by") != "" || str(part, "blocked") != "no_organization" {
		t.Fatalf("a customer in no organization: %s, want blocked no_organization", compact(part))
	}
	j.tg.ok(t, time.Minute, "api", "tenant", "outreach", "stop", "--id", j.tenant)
	if part := j.overview(t); str(part, "stopped_by") != "owner" || str(part, "stopped_at") == "" {
		t.Errorf("after stop: %s", compact(part))
	}
	j.tg.ok(t, time.Minute, allow...)
	if part := j.overview(t); str(part, "stopped_by") != "" {
		t.Errorf("after allow: %s", compact(part))
	}
}

// approve sends the one draft the operator chose.
func (j *customerOutreachJourney) approve(t *testing.T) {
	id := strings.TrimSpace(os.Getenv("GREGALE_E2E_OUTREACH_MESSAGE"))
	if id == "" {
		t.Skip("GREGALE_E2E_OUTREACH_MESSAGE names no draft; approving one mails a real customer")
	}
	read := func() map[string]any {
		return object(t, j.tg.ok(t, time.Minute, "api", "tenant", "outreach", "read", "--message", id).stdout)
	}
	doc := read()
	if str(doc, "status") != "draft" || str(doc, "blocked") != "" {
		t.Fatalf("message %s is not a draft that can be sent: %s", id, compact(doc))
	}
	if body := str(doc, "preview.body"); str(doc, "preview.title") == "" || !strings.Contains(body, "[stop link]") || strings.Contains(body, "token=") {
		t.Fatalf("the preview lacks its text or shows a real link: %s", compact(doc))
	}
	j.tg.ok(t, time.Minute, "api", "tenant", "outreach", "approve", "--message", id)
	if res := j.tg.run(t, time.Minute, "api", "tenant", "outreach", "approve", "--message", id); res.exit == 0 {
		t.Errorf("the draft was approved twice: %s", res.stdout)
	}
	eventually(t, "the approved email is sent", 5*time.Minute, 10*time.Second, func() (bool, string) {
		doc := read()
		if doc["finished_at"] != nil && str(doc, "status") != "sent" {
			t.Fatalf("the email was not sent: %s", compact(doc))
		}
		return str(doc, "status") == "sent", compact(doc)
	})
}
