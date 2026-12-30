package journeys

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// A sign-in with a credential the agent knows only by name, end to end
// against a deployed Gregale (ADR-20261202083459 amendment 2): a browser
// session is created with a typed credential for example.com and types it
// with type_secret into a login page there. The page itself proves the value
// arrived, by its length and sum; no answer carries it, not the snapshot,
// the network capture or a Playwright MCP snapshot. The same credential is
// refused on another site and in a field that is not a text box.
//
// The pages are mocked answers for example.com and example.org, so the
// journey needs request rules. The guest command ships with the agent-base
// image; an older image fails these checks.
func TestSandboxBrowserTypeSecret(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &sandboxJourney{tg: tg, label: tg.slug("sbxp"), top: t}
	p := &browserSecret{b: &browserFeatures{j: j}, value: "E2e-" + tg.slug("pw") + "-&<9"}
	s := newStory(t)
	if !s.step("create_session_with_typed_credential", p.create) {
		return
	}
	if j.id == "" {
		t.Skip("typed credentials on browser sessions are not offered here")
	}
	if !s.step("type_secret_signs_in", p.signIn) {
		return
	}
	s.check("no_answer_carries_the_value", p.answersLeaveItOut)
	s.check("refused_on_another_site", p.otherSite)
	s.check("refused_in_a_checkbox", p.wrongField)
}

const (
	secretPageURL      = "https://example.com/gregale-e2e-login"
	secretOtherPageURL = "https://example.org/gregale-e2e-login"
)

// secretPage says in its title how long the password is and what its
// characters add up to, sends it once in a URL, and shows it in its text, as
// a careless page would.
const secretPage = `<!doctype html><title>login</title><input id=p type=password aria-label="Password"><input id=c type=checkbox>` +
	`<p id=echo></p><script>const p=document.getElementById('p');p.addEventListener('input',()=>{const v=p.value;` +
	`document.getElementById('echo').textContent='You typed '+v;` +
	`document.title='typed:'+v.length+':'+[...v].reduce((n,ch)=>n+ch.charCodeAt(0),0);});` +
	`p.addEventListener('keydown',(e)=>{if(e.key==='Enter')fetch('/gregale-e2e-login?p='+encodeURIComponent(p.value));});</script>`

type browserSecret struct {
	b     *browserFeatures
	value string
	// answers is every answer the actions gave.
	answers strings.Builder
}

func (p *browserSecret) create(t *testing.T) {
	j := p.b.j
	j.key, _ = j.tg.scopedKeyWithID(t, j.cleanupOwner(t), "sandbox", "deploy:write", "sandboxes:write")
	mock := func(id, url string) map[string]any {
		return map[string]any{"id": id, "url": url + "*", "action": "mock", "status": 200,
			"headers": map[string]string{"Content-Type": "text/html"}, "body": secretPage}
	}
	res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes", map[string]any{"browser": true, "ram_mb": 2048,
		"network": map[string]any{"mode": "web"}, "preset": "codex", "labels": map[string]string{"e2ej": j.label},
		"credentials":   []map[string]any{{"use": "type", "name": "e2e-login", "hosts": []string{"example.com"}, "value": p.value}},
		"request_rules": []map[string]any{mock("page", secretPageURL), mock("other", secretOtherPageURL)}}, j.key)
	if strings.Contains(string(res.body), p.value) {
		t.Fatal("the create answer carries the credential's value")
	}
	if res.err != nil || res.status/100 != 2 {
		j.skipUnavailable(t, res)
		if code := problemCode(res.body); code == "sandbox_browser_request_rules_unavailable" || code == "sandbox_unsupported" ||
			code == "agent_limit" || notReleased(code, res.body) || strings.Contains(string(res.body), "goes with a desktop session") {
			t.Skipf("not offered here: %s", tail(string(res.body), 300))
		}
		t.Fatalf("create the session: %s", j.tg.redact(res.String()))
	}
	var v sandboxView
	if json.Unmarshal(res.body, &v) != nil || v.ID == "" {
		t.Fatalf("create answered no id: %s", tail(string(res.body), 500))
	}
	j.id = v.ID
	key, id := j.key, v.ID
	j.cleanupOwner(t).Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, key) })
	j.token = j.waitReady(t, j.id)
}

// act runs an action that must end cleanly and keeps its answer.
func (p *browserSecret) act(t *testing.T, body map[string]any) string {
	t.Helper()
	end := p.b.mustAct(t, body)
	answer := string(end.Result) + end.Output
	p.answers.WriteString(answer + "\n")
	return answer
}

func (p *browserSecret) signIn(t *testing.T) {
	p.act(t, map[string]any{"kind": "navigate", "url": secretPageURL})
	answer := p.act(t, map[string]any{"kind": "type_secret", "selector": "#p", "name": "e2e-login", "submit": true})
	sum := 0
	for _, ch := range p.value {
		sum += int(ch)
	}
	if want := fmt.Sprintf("typed:%d:%d", len(p.value), sum); !strings.Contains(answer, want) {
		t.Errorf("the page did not get the credential's value: its title is not %q", want)
	}
	if !strings.Contains(answer, `"typed_secret"`) {
		t.Error("the answer does not say where the credential was typed")
	}
}

// answersLeaveItOut reads the page and its traffic again, every way an agent
// can, and finds the value in none of the journey's answers.
func (p *browserSecret) answersLeaveItOut(t *testing.T) {
	p.act(t, map[string]any{"kind": "wait", "wait_for": "ms", "wait_ms": 1000})
	if page := p.act(t, map[string]any{"kind": "snapshot"}); !strings.Contains(page, "You typed") {
		t.Error("the snapshot does not show the page's echo, so it proves nothing")
	}
	if network := p.act(t, map[string]any{"kind": "network"}); !strings.Contains(network, "gregale-e2e-login?p=") {
		t.Error("the network read does not show the page's own request, so it proves nothing")
	}
	p.act(t, map[string]any{"kind": "mcp", "tool": "browser_snapshot", "arguments": map[string]any{}})
	all := p.answers.String()
	for _, form := range []string{p.value, "%26%3C9", "&amp;&lt;9", `\u003c9`} {
		if strings.Contains(all, form) {
			t.Errorf("an answer carries the credential's value (as a form ending %q)", form[max(0, len(form)-4):])
		}
	}
}

// refused: type_secret on what the page now shows ends with a refusal.
func (p *browserSecret) refused(t *testing.T, selector string) {
	t.Helper()
	end, code := p.b.act(t, map[string]any{"kind": "type_secret", "selector": selector, "name": "e2e-login"})
	if code != "" {
		t.Fatalf("type_secret refused before it ran: %s", code)
	}
	if end.ExitCode == nil || *end.ExitCode == 0 {
		t.Errorf("the credential was typed into %s", selector)
	}
	if strings.Contains(string(end.Result)+end.Output, p.value) {
		t.Error("the refusal carries the credential's value")
	}
}

func (p *browserSecret) otherSite(t *testing.T) {
	p.act(t, map[string]any{"kind": "navigate", "url": secretOtherPageURL})
	p.refused(t, "#p")
}

func (p *browserSecret) wrongField(t *testing.T) {
	p.act(t, map[string]any{"kind": "navigate", "url": secretPageURL})
	p.refused(t, "#c")
}
