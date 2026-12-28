package journeys

import (
	"net/http"
	"strconv"
	"testing"
	"time"
)

// Every address, as ranges the API takes (it refuses /0), and one nobody has.
var (
	everyIP = []string{"0.0.0.0/1", "128.0.0.0/1", "::/1", "8000::/1"}
	noIP    = []string{"192.0.2.1"}
)

// Sandbox preview IP allowlists (ADR-20261224140700): a port answers only
// the addresses on its list, besides its token, and keeps the list when it
// is exposed again; the account's list is managed with the CLI.
func TestSandboxPreviewAllowlist(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &sandboxJourney{tg: tg, label: tg.slug("sbxallow")}
	j.key = tg.scopedKey(t, "sandbox-preview-allowlist", "sandboxes:write")
	s := newStory(t)
	s.check("port_answers_its_list_only", j.portAllowlist)
	s.check("account_list_from_the_cli", j.accountAllowlist)
}

func (j *sandboxJourney) portAllowlist(t *testing.T) {
	id := j.createSession(t, map[string]any{"preset": "codex"})
	t.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key) })
	token := j.waitReady(t, id)
	const port = 8080
	res := j.data(http.MethodPost, id, token, "/exec", nil, map[string]any{
		"cmd": []string{"node", "-e", `require("http").createServer((q,s)=>s.end("allowlist-ok")).listen(8080)`}, "background": true,
	})
	if res.err != nil || res.status/100 != 2 {
		t.Fatalf("start a server in the guest: %s", j.tg.redact(res.String()))
	}
	get := j.exposePreview(t, id, port)
	eventually(t, "the preview answers", time.Minute, time.Second, func() (bool, string) {
		status, body := get(true)
		return status == http.StatusOK && body == "allowlist-ok", strconv.Itoa(status) + " " + tail(body, 200)
	})
	expose := func(extra map[string]any) {
		t.Helper()
		body := map[string]any{"port": port, "visibility": "private"}
		for k, v := range extra {
			body[k] = v
		}
		res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes/"+id+"/ports", body, j.key)
		if res.err != nil {
			t.Fatalf("expose port: %v", res.err)
		}
		j.registerPreviewToken(res.body)
		if code := problemCode(res.body); code == "sandbox_unsupported" || (code == "agent_limit" && problemLimit(res.body) == 0) {
			t.Skipf("IP allowlists are unavailable here: %s", code)
		}
		if res.status/100 != 2 {
			t.Fatalf("expose port with %v: %s", extra, j.tg.redact(res.String()))
		}
	}
	// Gateways cache a route for 5 seconds.
	wantStatus := func(what string, want int) {
		t.Helper()
		eventually(t, what, 30*time.Second, time.Second, func() (bool, string) {
			status, body := get(true)
			return status == want, strconv.Itoa(status) + " " + tail(body, 200)
		})
	}
	expose(map[string]any{"allowed_ips": noIP})
	wantStatus("a client off the list gets 404 with the token", http.StatusNotFound)
	expose(nil)
	// Long enough for a gateway that dropped the list to show it.
	time.Sleep(8 * time.Second)
	if status, _ := get(true); status != http.StatusNotFound {
		t.Errorf("the port exposed again without a list = %d, want its list kept (404)", status)
	}
	expose(map[string]any{"allowed_ips": everyIP})
	wantStatus("a client on the list gets the page", http.StatusOK)
	if status, _ := get(false); status != http.StatusNotFound {
		t.Errorf("a client on the list without the token = %d, want 404", status)
	}
	expose(map[string]any{"allowed_ips": noIP})
	wantStatus("the list changes on a live session", http.StatusNotFound)
	expose(map[string]any{"allowed_ips": []string{}})
	wantStatus("a cleared list restricts nothing", http.StatusOK)
}

// accountAllowlist uses ranges that admit everyone: the account's list holds
// on the sessions other tests run at the same time.
func (j *sandboxJourney) accountAllowlist(t *testing.T) {
	policy := func(args ...string) []string {
		t.Helper()
		res := j.tg.run(t, time.Minute, append([]string{"sandbox", "preview", "policy"}, append(args, "--json")...)...)
		j.skipCLIUnavailable(t, res, "IP allowlists on sandbox ports", "SandboxPreviewAllowedIPsMax")
		if res.exit != 0 {
			if code := res.problemCode(); code == "capability_not_released" || code == "capacity_unavailable" || code == "sandbox_previews_off" {
				t.Skipf("sandbox previews are unavailable here: %s", code)
			}
			t.Fatalf("sandbox preview policy %v: exit %d: %s", args, res.exit, j.tg.redact(tail(string(res.stderr), 500)))
		}
		return stringList(object(t, res.stdout)["allowed_ips"])
	}
	if had := policy("get"); len(had) != 0 {
		t.Skip("the account already has a sandbox IP allowlist; leaving it alone")
	}
	args := []string{"set"}
	for _, r := range everyIP {
		args = append(args, "--allow-ip", r)
	}
	t.Cleanup(func() {
		j.tg.apiCall(http.MethodPut, "/v1/sandbox-preview-policy", map[string]any{"allowed_ips": []string{}}, j.key)
	})
	if got := policy(args...); len(got) != len(everyIP) {
		t.Errorf("set answered %v, want %v", got, everyIP)
	}
	if got := policy("get"); len(got) != len(everyIP) {
		t.Errorf("get after set = %v, want %v", got, everyIP)
	}
	if got := policy("clear"); len(got) != 0 {
		t.Errorf("clear answered %v, want none", got)
	}
}
