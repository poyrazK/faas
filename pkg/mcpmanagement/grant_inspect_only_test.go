package mcpmanagement

import (
	"errors"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestHostedGrantInspectOnlyIsStickyAndDrainsOldServer(t *testing.T) {
	g := &oauthGrant{
		renewable: true, scopes: []string{scopeRead, scopeWrite, scopeInvoke, scopePrivateInvoke, scopePublish},
		capabilities: []string{api.ScopeEnvWrite}, server: new(mcp.Server), inflight: 1,
		client: api.NewClient("https://api.gregale.test", "fixture"),
	}
	r := &remoteServer{opts: HTTPOptions{AllowWrites: true, AllowToolPublishing: true, AllowToolInvocation: true, AllowPrivateToolInvocation: true}}
	initial := r.grantOptions(g, nil, nil)
	if !initial.AllowWrites || !initial.AllowToolPublishing || !initial.AllowToolInvocation || !initial.AllowPrivateToolInvocation {
		t.Fatal("test fixture must expose write and invocation tools before reduction")
	}
	if err := observeInspectOnlyLocked(g, nil); err != nil || g.inspectOnly {
		t.Fatalf("omitted scopes should not imply a reduction: %v", err)
	}
	if err := observeInspectOnlyLocked(g, []string{api.ScopeAppsRead}); !errors.Is(err, errGrantReadOnlyTransition) {
		t.Fatalf("expected earlier requests to drain: %v", err)
	}
	// A request whose scope read happened before the reduction must not
	// reacquire the old tool server while it drains.
	if err := observeInspectOnlyLocked(g, []string{api.ScopeAppsRead, api.ScopeDeployWrite}); !errors.Is(err, errGrantReadOnlyTransition) {
		t.Fatalf("stale scope observation reopened the grant: %v", err)
	}
	g.inflight = 0
	if err := observeInspectOnlyLocked(g, []string{api.ScopeAppsRead}); err != nil || g.server != nil || !g.inspectOnly {
		t.Fatalf("expected a fresh inspect-only server: %v", err)
	}
	opts := r.grantOptions(g, nil, nil)
	if opts.AllowWrites || opts.AllowToolPublishing || opts.AllowToolInvocation || opts.AllowPrivateToolInvocation || len(opts.Capabilities) != 0 {
		t.Fatalf("reduced grant still exposes actions: %+v", opts)
	}
	if !g.inspectOnly || len(g.scopes) != 5 {
		t.Fatal("changing effective permission should leave the OAuth grant identity and consent intact")
	}
}

