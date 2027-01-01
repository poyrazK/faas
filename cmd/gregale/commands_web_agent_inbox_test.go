package main_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// handleInbox plays the parts of apid behind `agent connect handoff`,
// `agent connect questions` and `agent questions`, and the object store.
func (f *fakeWebAgentAPI) handleInbox(w http.ResponseWriter, r *http.Request, call string, path []string, raw []byte) bool {
	reply := func(value any) bool { _ = json.NewEncoder(w).Encode(value); return true }
	last := path[len(path)-1]
	switch {
	case call == "GET /v1/capabilities":
		return reply(map[string]any{"capabilities": []map[string]any{{"key": "object-storage-compute", "enabled": !f.noBind, "unavailable_detail": "Not on this plan."}}})
	case call == "POST /v1/email/test-domain":
		return reply(api.EmailDomain{Name: "acme.test.gregale.dev", Test: true})
	case call == "GET /v1/email/domains":
		page := api.ListEmailDomainsResponse{}
		i, _ := strconv.Atoi(r.URL.Query().Get("after"))
		if i < len(f.domains) {
			page.Domains = f.domains[i : i+1]
		}
		if i+1 < len(f.domains) {
			page.Next = strconv.Itoa(i + 1)
		}
		return reply(page)
	case r.Method == http.MethodGet && f.binding != nil && slices.Contains(path, "buckets") && strings.HasSuffix(last, "bindings"):
		return reply(api.ObjectStorageComputeBindingList{Items: []api.ObjectStorageComputeBinding{*f.binding}})
	case call == "GET /v1/crons":
		crons := []api.CronResponse{}
		for i, cron := range f.crons {
			crons = append(crons, api.CronResponse{ID: fmt.Sprint(i), Path: cron.Path, Enabled: true})
		}
		return reply(crons)
	case call == "POST /v1/crons":
		var req api.CreateCronRequest
		_ = json.Unmarshal(raw, &req)
		f.crons = append(f.crons, req)
		return reply(api.CronResponse{ID: "c"})
	case r.Method == http.MethodGet && last == "buckets":
		return reply(api.ObjectBucketList{Items: f.buckets})
	case r.Method == http.MethodPost && last == "buckets":
		var req api.CreateObjectBucketRequest
		_ = json.Unmarshal(raw, &req)
		f.buckets = append(f.buckets, api.ObjectBucket{ID: "b1", Name: req.Name, Scope: req.Scope, Public: req.Public, State: "ready"})
		return reply(f.buckets[0])
	case r.Method == http.MethodGet && last == "objects":
		page := api.BucketObjectPage{}
		for key := range f.objects {
			if strings.HasPrefix(key, r.URL.Query().Get("prefix")) {
				page.Items = append(page.Items, api.BucketObject{Key: key})
			}
		}
		slices.SortFunc(page.Items, func(a, b api.BucketObject) int { return strings.Compare(a.Key, b.Key) })
		return reply(page)
	case last == "signed-url":
		var req api.ObjectSignRequest
		_ = json.Unmarshal(raw, &req)
		return reply(api.ObjectSignedRequest{URL: "http://" + r.Host + "/store/" + req.Key, Method: req.Method})
	case strings.HasPrefix(r.URL.Path, "/store/"):
		_, _ = w.Write([]byte(f.objects[strings.TrimPrefix(r.URL.Path, "/store/")]))
		return true
	}
	return false
}

func TestCmdWebAgentConnectHandoff(t *testing.T) {
	p := connectedAgent(t)
	p.api.domains = []api.EmailDomain{{Name: "acme.test.gregale.dev", Status: "verified", Test: true}, {Name: "pending.test", Status: "pending"}, {Name: "example.test", Status: "verified"}}
	run := func(args ...string) int {
		captureAddDatadogStdout(t)
		return main.CmdWebAgents(append([]string{"connect", "handoff", "--path", "support"}, args...))
	}
	for _, args := range [][]string{
		{"--to", "#support"},           // Slack is not connected
		{"--to", "team@example.test"},  // mail to someone else needs a sender
		{"--to", "Team <a@b.example>"}, // more than an address
		{"--to", "nobody"},
		{"--to", "team@example.test", "--from", "agent@other.test"},            // not the account's domain
		{"--to", "team@example.test", "--from", "agent@pending.test"},          // not verified
		{"--to", "team@example.test", "--from", "agent@acme.test.gregale.dev"}, // only sends to the owner
	} {
		if code := run(args...); code == 0 || p.secret("AGENT_HANDOFF_TO") != "" {
			t.Fatalf("connect handoff %v = %d and was stored", args, code)
		}
	}
	if code := run(); code != 0 {
		t.Fatalf("connect handoff = %d", code)
	}
	if to, from, mail := p.secret("AGENT_HANDOFF_TO"), p.secret("AGENT_HANDOFF_FROM"), p.secret("GREGALE_EMAIL_URL"); to != "owner@example.test" || from != "agent@acme.test.gregale.dev" || !strings.HasSuffix(mail, "/v1/email") {
		t.Fatalf("handoff goes to %q from %q through %q", to, from, mail)
	}
	if !slices.ContainsFunc(p.api.calls, func(call string) bool { return strings.Contains(call, "/v1/email/bindings/support/production") }) {
		t.Fatalf("the agent may not send email: %v", p.api.calls)
	}
	if code := run("--to", "team@example.test", "--from", "agent@example.test"); code != 0 || p.secret("AGENT_HANDOFF_FROM") != "agent@example.test" {
		t.Fatalf("connect handoff with a sender = %d, from %q", code, p.secret("AGENT_HANDOFF_FROM"))
	}
	p.api.secrets["SLACK_BOT_TOKEN"] = "xoxb-1-test"
	if code := run("--to", "#support"); code != 0 || p.secret("AGENT_HANDOFF_TO") != "#support" {
		t.Fatalf("connect handoff to Slack = %d, to %q", code, p.secret("AGENT_HANDOFF_TO"))
	}
	if p.secret("AGENT_HANDOFF_LIVE") != "" {
		t.Fatal("the team answers in the chat although nobody asked for that")
	}
	if code := run("--to", "team@example.test", "--from", "agent@example.test", "--live"); code == 0 {
		t.Fatal("--live was accepted for email")
	}
	p.beforeLive = true
	if code := run("--to", "#support", "--live"); code == 0 || p.secret("AGENT_HANDOFF_LIVE") != "" {
		t.Fatalf("--live for an older agent = %d", code)
	}
	p.beforeLive = false
	if code := run("--to", "#support", "--live"); code != 0 || p.secret("AGENT_HANDOFF_LIVE") != "on" {
		t.Fatalf("connect handoff --live = %d, %q", code, p.secret("AGENT_HANDOFF_LIVE"))
	}
	// Mail cannot be answered in the chat, so the team leaves it.
	if code := run("--to", "team@example.test", "--from", "agent@example.test"); code != 0 || p.secret("AGENT_HANDOFF_LIVE") != "off" {
		t.Fatalf("connect handoff to email again = %d, live %q", code, p.secret("AGENT_HANDOFF_LIVE"))
	}
	if code := main.CmdWebAgents([]string{"connect", "mcp", "--path", "support", "--live"}); code == 0 {
		t.Fatal("--live was accepted for another place")
	}
	if code := main.CmdWebAgents([]string{"connect", "mcp", "--path", "support", "--to", "#support"}); code == 0 {
		t.Fatal("--to was accepted for another place")
	}
}

func TestCmdWebAgentConnectQuestions(t *testing.T) {
	p := connectedAgent(t)
	p.old = true
	if code, _ := connect(t, "questions"); code == 0 || len(p.api.calls) != 0 {
		t.Fatalf("an old agent was changed: %d %v", code, p.api.calls)
	}
	p.old, p.api.noBind = false, true
	if code, _ := connect(t, "questions"); code == 0 || len(p.api.calls) != 0 {
		t.Fatalf("a plan without bindings got a bucket: %d %v", code, p.api.calls)
	}
	p.api.noBind = false

	// Nothing is saved without the cron that deletes it again.
	p.api.fail = "POST /v1/crons"
	if code, _ := connect(t, "questions"); code == 0 || p.secret("AGENT_SAVE_QUESTIONS") != "" {
		t.Fatalf("saving is on without a cleanup: %d", code)
	}
	p.api.fail = ""
	for range 2 { // running it again changes nothing
		if code, got := connect(t, "questions"); code != 0 || got["connected"] != true {
			t.Fatalf("connect questions = %d %v", code, got)
		}
	}
	if len(p.api.crons) != 1 || p.api.crons[0].Path != "/v1/cleanup" || len(p.api.buckets) != 1 || p.api.buckets[0].Public || p.secret("AGENT_SAVE_QUESTIONS") != "on" {
		t.Fatalf("crons %+v, buckets %+v, secrets %v", p.api.crons, p.api.buckets, p.api.secrets)
	}
}

func TestCmdWebAgentConnectQuestionsKeepsWhatIsThere(t *testing.T) {
	p := connectedAgent(t)
	good := api.ObjectStorageComputeBinding{ID: "bind-1", Scope: "default", Prefix: "GREGALE_S3_QUESTIONS"}
	good.Credential.Permission = api.ObjectBucketPermissionReadWrite
	readOnly, part, keyless := good, good, good
	readOnly.Credential.Permission = api.ObjectBucketPermissionRead
	part.KeyPrefix, keyless.Keyless = "a/", true
	const saved = "answered/2026-12-01/000000002-0123456789abcdef-2.json"
	for name, tc := range map[string]struct {
		object  string
		binding api.ObjectStorageComputeBinding
		ok      bool
	}{
		"set up before": {saved, good, true},
		"other files":   {"answered/1042.json", good, false},
		"read only":     {saved, readOnly, false},
		"part of it":    {saved, part, false},
		"no stored key": {saved, keyless, false},
	} {
		p.api.buckets = []api.ObjectBucket{{ID: "b1", Name: "questions", Scope: "default", State: "ready"}}
		p.api.objects, p.api.binding = map[string]string{saved: "{}", tc.object: "{}"}, &tc.binding
		delete(p.api.secrets, "AGENT_SAVE_QUESTIONS")
		code, _ := connect(t, "questions")
		if (code == 0) != tc.ok || (p.secret("AGENT_SAVE_QUESTIONS") == "on") != tc.ok {
			t.Errorf("%s: connect questions = %d, saving %q", name, code, p.secret("AGENT_SAVE_QUESTIONS"))
		}
	}
}

func TestCmdWebAgentQuestions(t *testing.T) {
	p := connectedAgent(t)
	questions := func(args ...string) (int, string) {
		out := captureAddDatadogStdout(t)
		code := main.CmdWebAgents(append([]string{"questions", "--path", "support"}, args...))
		return code, out.String()
	}
	if code, _ := questions(); code == 0 {
		t.Fatal("questions worked before they were turned on")
	}
	p.api.buckets = []api.ObjectBucket{{ID: "b0", Name: "questions", Scope: "staging", State: "ready"}, {ID: "b1", Name: "questions", Scope: "default", State: "ready"}}
	if code, out := questions(); code != 0 || !strings.Contains(out, "answered every question") {
		t.Fatalf("no questions = %d %q", code, out)
	}
	today, before := time.Now().UTC(), time.Now().UTC().AddDate(0, 0, -3)
	saved := func(question, answer string, unanswered ...string) string {
		raw, _ := json.Marshal(map[string]any{"at": today, "chat": "c", "question": question, "answer": answer, "unanswered": unanswered})
		return string(raw)
	}
	p.api.objects = map[string]string{
		"unanswered/" + before.Format(time.DateOnly) + "/090000000-c-1.json": saved("fax?", "I do not know.", "Do you have a fax?"),
		"unanswered/" + today.Format(time.DateOnly) + "/000000001-c-1.json":  saved("x", "I do not know.", "Do you ship\x1b[2J to\nNorway?"),
		"answered/" + today.Format(time.DateOnly) + "/000000002-c-2.json":    saved("Hello?", "Hi!"),
	}
	code, out := questions()
	norway, fax := strings.Index(out, "to Norway?"), strings.Index(out, "Do you have a fax?")
	if code != 0 || norway < 0 || fax < norway || strings.Contains(out, "\x1b") || strings.Contains(out, "Hello?") {
		t.Fatalf("questions = %d %q", code, out)
	}
	if code, out = questions("--days", "2"); code != 0 || strings.Contains(out, "fax") {
		t.Fatalf("questions --days 2 = %d %q", code, out)
	}
	if code, out = questions("--all", "--limit", "2"); code != 0 || !strings.Contains(out, "Q: Hello?\n  A: Hi!") || !strings.Contains(out, "(not answered)") || !strings.Contains(out, "newest 2") {
		t.Fatalf("questions --all = %d %q", code, out)
	}
	if slices.ContainsFunc(p.api.calls, func(call string) bool { return strings.Contains(call, "/buckets/b0/") }) {
		t.Fatalf("read another environment's bucket: %v", p.api.calls)
	}
	for _, args := range [][]string{{"--days", "31"}, {"--limit", "0"}, {"extra"}} {
		if code, _ := questions(args...); code == 0 {
			t.Errorf("questions %v was accepted", args)
		}
	}
}
