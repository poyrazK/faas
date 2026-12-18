package agentsearch

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

const testID = "10000000-1111-2222-3333-444444444444"

func TestSearchPolicies(t *testing.T) {
	valid := "\"provider\":\"tavily\",\"integration_id\":\"" + testID + "\""
	for _, raw := range []string{
		"{}", `{"search":{}}`, `{"search":{"provider":"brave","integration_id":"bad"}}`,
		`{"search":{` + valid + `,"anonymous":true}}`, `{"search":{` + valid + `,"max_results":11}}`,
		`{"search":{` + valid + `,"endpoint":"https://example.org"}}`,
		`{"search":{` + valid + `,"allow_domains":["*.example.org"]}}`,
		`{"search":{` + valid + `,"fallback":{` + valid + `}}}`,
	} {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Errorf("allowed %s", raw)
		}
	}
	p, err := Parse([]byte(`{"search":{` + valid + `,"max_results":2,"allow_domains":["EXAMPLE.ORG"],"deny_domains":["blocked.example.org"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"badexample.org", "example.org.evil.org", "blocked.example.org", "sub.blocked.example.org", "localhost", "127.0.0.1"} {
		if p.Allows(host) {
			t.Errorf("allowed %s", host)
		}
	}
	if !p.Allows("www.example.org") {
		t.Fatal("denied subdomain")
	}
	for _, raw := range []string{`{}`, `{"query":"   "}`, `{"query":"a","url":"https://other"}`, `{"query":"a","limit":0}`, `{"query":"a","limit":11}`, `{"query":"a"}{}`, `{"query":"` + strings.Repeat("a", 513) + `"}`} {
		if _, err := p.Decode([]byte(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	if q, err := p.Decode([]byte(`{"query":"  test "}`)); err != nil || q.Query != "test" || q.Limit != 2 {
		t.Errorf("query %+v %v", q, err)
	}
	for _, raw := range []string{"http://search.example.org", "https://localhost", "https://127.0.0.1", "https://user@search.example.org", "https://search.example.org/path", "https://search.example.org?q=x"} {
		if _, _, err := Route(Custom, raw); err == nil {
			t.Errorf("accepted origin %s", raw)
		}
	}
	if _, _, err := Route(Brave, "https://example.org"); err == nil {
		t.Fatal("overrode Brave")
	}
}

func TestSearchAdapters(t *testing.T) {
	for _, tc := range []struct{ provider, origin, header, key, part, wire string }{
		{Brave, "https://api.search.brave.com", "X-Subscription-Token", "secret-key", `"result_filter":["web"]`, `{"web":{"results":[{"title":"A","url":"https://a.example","description":"abc"}]}}`},
		{Tavily, "https://api.tavily.com", "Authorization", "Bearer secret-key", `"max_results":2`, `{"results":[{"title":"A","url":"https://a.example","content":"abc"}]}`},
		{Exa, "https://api.exa.ai", "X-Api-Key", "secret-key", `"numResults":2`, `{"results":[{"title":"A","url":"https://a.example","highlights":["abc"]}]}`},
		{SearXNG, "https://s.example", "Authorization", "", "format=json&q=a+test", `{"results":[{"title":"A","url":"https://a.example","content":"abc"}]}`},
		{Custom, "https://c.example", "Authorization", "Bearer secret-key", `"limit":2`, `{"results":[{"title":"A","url":"https://a.example","snippet":"abc"}]}`},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			b := Binding{Provider: tc.provider, Anonymous: tc.provider == SearXNG}
			r, err := b.Request(context.Background(), tc.origin, "Bearer secret-key", Query{"a test", 2})
			if err != nil {
				t.Fatal(err)
			}
			data, _ := io.ReadAll(r.Body)
			if r.Method != "POST" || r.URL.RawQuery != "" || r.Header.Get(tc.header) != tc.key || !strings.Contains(string(data), tc.part) || strings.Contains(string(data), "secret-key") {
				t.Fatalf("bad provider request %v %s", r.URL, data)
			}
			policy := Policy{Binding: b}
			out, err := policy.Normalize(tc.provider, 2, []byte(tc.wire), "Bearer secret-key")
			if err != nil || out.Source != "provider:"+tc.provider || !out.Untrusted || out.ResultCount != 1 || out.Results[0].Snippet != "abc" || out.Results[0].Rank != 1 {
				t.Errorf("response %+v %v", out, err)
			}
		})
	}
}

func TestSearchBoundedResults(t *testing.T) {
	p := Policy{AllowDomains: []string{"example.org"}}
	input := `{"results":[{"url":"javascript:x"},{"url":"https://evil.org"},{"url":"https://user@example.org"},{"url":"https://example.org/leak","snippet":"secret-key"},{"url":"https://example.org/doc#section","title":"guide","snippet":"` + strings.Repeat("a", 3000) + `"},{"url":"https://example.org/doc"},{"url":"https://example.org/new"}]}`
	out, err := p.Normalize(Custom, 1, []byte(input), "Bearer secret-key")
	text, marshalErr := json.Marshal(out)
	if err != nil || marshalErr != nil || out.ResultCount != 1 || !out.Truncated || out.Results[0].URL != "https://example.org/doc" || len(out.Results[0].Snippet) > api.AgentSearchMaxSnippetBytes || strings.Contains(string(text), "secret-key") {
		t.Fatalf("response %s %v", text, err)
	}
	for _, bad := range []string{"{}", `{"error":"secret-key"}`, `{"results":[]}` + strings.Repeat(" ", api.AgentSearchMaxResponseBytes)} {
		if _, err := p.Normalize(Custom, 1, []byte(bad), ""); err == nil {
			t.Fatal("accepted malformed or oversized response")
		}
	}
}

func TestSearchKeepsInternationalAndFullyQualifiedHosts(t *testing.T) {
	open := Policy{}
	input := `{"results":[{"url":"https://münchen.de/a"},{"url":"https://example.com./x"}]}`
	out, err := open.Normalize(Custom, 5, []byte(input), "")
	if err != nil || out.ResultCount != 2 {
		t.Fatalf("results = %+v, %v; want both hosts kept", out, err)
	}
	allow := Policy{AllowDomains: []string{"xn--mnchen-3ya.de", "example.com"}, DenyDomains: []string{"blocked.example.com"}}
	for _, host := range []string{"münchen.de", "www.MÜNCHEN.de", "example.com.", "xn--mnchen-3ya.de"} {
		if !allow.Allows(host) {
			t.Errorf("denied %s", host)
		}
	}
	for _, host := range []string{"blocked.example.com.", "evil.org.", "münchen.org", "127.0.0.1."} {
		if allow.Allows(host) {
			t.Errorf("allowed %s", host)
		}
	}
}

func TestSearchSkipsHitWithMalformedQueryEscape(t *testing.T) {
	input := `{"web":{"results":[{"url":"https://shop.example.com/?q=50%off"},{"url":"https://example.org/ok"}]}}`
	out, err := Policy{}.Normalize(Brave, 5, []byte(input), "")
	if err != nil || out.ResultCount != 1 || out.Results[0].URL != "https://example.org/ok" {
		t.Fatalf("results = %+v, %v; want the well-formed hit only", out, err)
	}
}

func TestSearchAcceptsJSONNulls(t *testing.T) {
	p := Policy{MaxResults: 5}
	if q, err := p.Decode([]byte(`{"query":"golang generics","limit":null}`)); err != nil || q.Limit != min(5, api.AgentSearchDefaultResults) {
		t.Fatalf("null limit: %+v %v", q, err)
	}
	out, err := p.Normalize(Custom, 5, []byte(`{"results":[{"url":"https://example.org/a"}],"error":null}`), "")
	if err != nil || out.ResultCount != 1 {
		t.Fatalf("null error field: %+v %v", out, err)
	}
	if _, err := p.Normalize(Custom, 5, []byte(`{"results":[],"error":"quota"}`), ""); err == nil {
		t.Fatal("accepted a provider error")
	}
}

func TestSearchSkipsMalformedHitsAmongGoodOnes(t *testing.T) {
	input := `{"web":{"results":[{"url":"https://example.com/a b"},{"url":""},{"url":"/rel"},{"url":"https://bad..example.com/"},{"url":"https://example.org/ok"}]}}`
	out, err := Policy{}.Normalize(Brave, 5, []byte(input), "")
	if err != nil || out.ResultCount != 1 || out.Results[0].URL != "https://example.org/ok" {
		t.Fatalf("results = %+v, %v; want the one well-formed hit", out, err)
	}
}

func TestSearchQueryContract(t *testing.T) {
	p := Policy{Binding: Binding{Provider: Exa}, MaxResults: api.AgentSearchMaxResults}
	decode := func(query string) error {
		raw, err := json.Marshal(Query{Query: query})
		if err != nil {
			return err
		}
		_, err = p.Decode(raw)
		return err
	}
	if err := decode(strings.Repeat("界", 512)); err != nil {
		t.Fatal(err)
	}
	if decode(strings.Repeat("界", 513)) == nil {
		t.Fatal("accepted 513 Unicode characters")
	}
	// MCP clients send null for omitted optional arguments.
	if _, err := p.Decode([]byte(`{"query":"term","limit":null}`)); err != nil {
		t.Fatalf("rejected a null limit: %v", err)
	}
	for _, primary := range []bool{true, false} {
		p.Binding, p.Fallback = Binding{Provider: Tavily}, nil
		if !primary {
			p.Binding, p.Fallback = Binding{Provider: Exa}, &Binding{Provider: Tavily}
		}
		if decode(strings.Repeat("界", 400)) != nil || decode(strings.Repeat("界", 401)) == nil {
			t.Fatalf("incorrect Tavily character limit, primary=%v", primary)
		}
	}
	p.Binding, p.Fallback = Binding{Provider: Exa}, nil
	words := strings.TrimSpace(strings.Repeat("word ", 76))
	if err := decode(words); err != nil {
		t.Fatal(err)
	}
	for _, primary := range []bool{true, false} {
		p.Binding.Provider = Brave
		if !primary {
			p.Binding.Provider = Tavily
			p.Fallback = &Binding{Provider: Brave}
		}
		if decode(words) == nil || decode(strings.TrimPrefix(words, "word ")) != nil {
			t.Fatalf("incorrect Brave word limit, primary=%v", primary)
		}
	}
}

func TestSearchResponseShapeBeforeFiltering(t *testing.T) {
	p := Policy{AllowDomains: []string{"allowed.example"}}
	for _, tc := range []struct {
		name, provider, body string
		invalid              bool
	}{
		{"empty", Custom, `{"results":[]}`, false},
		{"filtered", Custom, `{"results":[{"url":"https://other.example/"}]}`, false},
		{"relative", Custom, `{"results":[{"url":"/docs"}]}`, true},
		{"missing host", SearXNG, `{"results":[{"url":"https:///path"}]}`, true},
		{"empty label", Custom, `{"results":[{"url":"https://bad..example.com/query"}]}`, true},
		{"bad port", Custom, `{"results":[{"url":"https://example.com:70000/path"}]}`, true},
		{"valid port filtered", Custom, `{"results":[{"url":"https://allowed.example:8443/path"}]}`, false},
		{"IP filtered", Custom, `{"results":[{"url":"https://[2001:db8::1]/path"}]}`, false},
		{"only broken hosts", Brave, `{"web":{"results":[{"url":"https://bad..example.com/"},{"url":"https://a b.example/"}]}}`, true},
		{"invalid escape", Tavily, `{"results":[{"url":"https://other.example/%zz"}]}`, true},
		{"broken query skipped", Custom, `{"results":[{"url":"https://allowed.example/?q=50%off"}]}`, false},
		{"relative and blank", Exa, `{"results":[{"url":"/c"},{"url":""}]}`, true},
		{"null hit", Custom, `{"results":[null]}`, true},
		{"wrong field", Custom, `{"results":[{"link":"https://allowed.example/"}]}`, true},
		{"blank URL", Tavily, `{"results":[{"url":"   "}]}`, true},
		{"null URL", Brave, `{"web":{"results":[{"url":null}]}}`, true},
		{"malformed and filtered", Exa, `{"results":[{"url":"https://other.example/a"},null]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := p.Normalize(tc.provider, 1, []byte(tc.body), "")
			if (err != nil) != tc.invalid || out.ResultCount != 0 {
				t.Fatalf("count=%d err=%v, want invalid=%t", out.ResultCount, err, tc.invalid)
			}
		})
	}
}
