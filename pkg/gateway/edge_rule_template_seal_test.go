package gateway

import (
	"context"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// The live gateway only ever matches the sealed JSON copy of a host policy.
// EdgeRuleTemplate had no exported fields, so on rc.425 every templated
// redirect went to "" and every templated header was empty (prod hunt r146).
func TestSealPolicyKeepsEdgeRuleTemplates(t *testing.T) {
	seal := func(to string) (*HostEntry, string) {
		t.Helper()
		entry := &HostEntry{
			Host: "app.example",
			Redirect: []EdgeRuleRedirectResolved{{
				ID: "r", StatusCode: 302, To: to,
				ToTemplate:      mustTemplate(t, to, api.EdgeRuleTemplateRedirect),
				HeaderTemplates: map[string]*api.EdgeRuleTemplate{"X-From": mustTemplate(t, "${host}", api.EdgeRuleTemplateHeader)},
			}},
			Headers: []EdgeRuleHeadersResolved{{
				ID:             "h",
				RequestHeaders: []EdgeRuleHeaderOp{{Name: "X-Path", Action: "set", Value: "${path} $$1", Template: mustTemplate(t, "${path} $$1", api.EdgeRuleTemplateHeader)}},
			}},
		}
		if err := entry.SealPolicy(); err != nil {
			t.Fatal(err)
		}
		ctx, err := WithPinnedHostPolicy(context.Background(), entry.Host, entry)
		if err != nil {
			t.Fatal(err)
		}
		pinned, ok := PinnedHostPolicy(ctx, entry.Host)
		if !ok {
			t.Fatal("no sealed copy pinned")
		}
		return pinned, PinnedHostPolicyRevision(ctx, entry.Host)
	}
	pinned, revision := seal("https://new.example${path}")
	in := api.EdgeRuleTemplateInput{Method: http.MethodGet, Host: "app.example", Path: "/a", EscapedPath: "/a"}
	if got := pinned.Redirect[0].ToTemplate.Expand(in); got != "https://new.example/a" {
		t.Errorf("sealed redirect target = %q", got)
	}
	if got := pinned.Redirect[0].HeaderTemplates["X-From"].Expand(in); got != "app.example" {
		t.Errorf("sealed redirect header = %q", got)
	}
	if got := pinned.Headers[0].RequestHeaders[0].Template.Expand(in); got != "/a $1" {
		t.Errorf("sealed request header = %q", got)
	}
	if _, other := seal("https://other.example${path}"); other == revision {
		t.Error("a changed template left the policy revision unchanged")
	}
}
