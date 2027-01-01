package journeys

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// widget puts the agents on a site: a customer the seller vouches for reads
// its runs there, and no other site can open the widget.
func (j *agentsSoldJourney) widget(t *testing.T) {
	const path, site = "/v1/account/agent-widget", "https://agents-sold.example.com"
	before := j.tg.apiCall(http.MethodGet, path, nil, j.tg.token)
	var had map[string]any
	switch {
	case before.status == http.StatusOK:
		had = jsonBody(t, before)
	case before.status != http.StatusNotFound || problemCode(before.body) != "agent_widget_not_found":
		t.Fatalf("read the widget: %s", before)
	}
	t.Cleanup(func() {
		var r httpResult
		if sites := asList(had["sites"]); len(sites) > 0 {
			r = j.tg.apiCall(http.MethodPut, path, map[string]any{"sites": sites, "visitor_messages": had["visitor_messages"],
				"visitor_messages_per_day": had["visitor_messages_per_day"]}, j.tg.token)
		} else {
			r = j.tg.apiCall(http.MethodDelete, path, nil, j.tg.token)
		}
		if r.status >= 300 {
			t.Errorf("restore the widget: %s", r)
		}
	})
	args := []string{"widget", "set", "--site", site}
	for _, s := range asList(had["sites"]) { // the account's own sites keep working
		if s, ok := s.(string); ok && s != site {
			args = append(args, "--site", s)
		}
	}
	doc := j.offerCLI(t, args...)
	key := str(doc, "key")
	if key == "" || !strings.Contains(str(doc, "script"), key) {
		t.Fatalf("widget: %s", compact(doc))
	}
	base := j.tg.api + "/v1/customer-agents/widget"
	if r := get(base + ".js"); r.status != http.StatusOK || !strings.Contains(r.header.Get("Content-Type"), "javascript") {
		t.Fatalf("the widget's script: status %d", r.status)
	}
	if r := get(base + "?key=" + key); r.status != http.StatusOK || !strings.Contains(r.header.Get("Content-Security-Policy"), site) {
		t.Fatalf("the widget's frame: status %d, policy %q", r.status, r.header.Get("Content-Security-Policy"))
	}

	link, err := url.Parse(str(j.offerCLI(t, "link", "create", "--tenant", j.fixed.tenant), "url"))
	if err != nil {
		t.Fatal("the link is not a URL")
	}
	secret := strings.TrimPrefix(link.Fragment, "link=")
	j.tg.addSensitive(secret)
	open := func(from string) httpResult {
		body, _ := json.Marshal(map[string]string{"key": key, "site": from, "link": secret})
		return send(http.MethodPost, base+"/session", map[string]string{"Content-Type": "application/json"}, body)
	}
	if r := open("https://elsewhere.example.com"); r.status != http.StatusForbidden || problemCode(r.body) != "agent_widget_site_not_allowed" {
		t.Fatalf("another site opened the widget: status %d %s", r.status, problemCode(r.body))
	}
	session := open(site)
	token := str(jsonBody(t, session), "token")
	if session.status != http.StatusCreated || token == "" {
		t.Fatalf("open the widget: status %d %s", session.status, problemCode(session.body))
	}
	j.tg.addSensitive(token)
	runs := func() httpResult {
		return fetch(http.MethodGet, base+"/self/agent-runs", map[string]string{"X-Gregale-Widget": token})
	}
	if r := runs(); r.status != http.StatusOK || !strings.Contains(string(r.body), j.fixed.runs[0]) || strings.Contains(string(r.body), j.usage.runs[0]) {
		t.Fatalf("the widget's runs: %s", r)
	}
	j.tg.ok(t, time.Minute, "agent", "offer", "link", "revoke", "--tenant", j.fixed.tenant)
	if r := runs(); r.status != http.StatusUnauthorized {
		t.Fatalf("a revoked session still reads: status %d, want 401", r.status)
	}
}
