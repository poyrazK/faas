package agentcontext_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
)

const sha = "0123456789abcdef0123456789abcdef01234567"

func gitSource(name, ref string) api.AgentContextSource {
	return api.AgentContextSource{Name: name, Kind: api.AgentContextSourceGit, Repository: "acme/shop", Ref: ref}
}

func TestNormalizeContextFillsDefaults(t *testing.T) {
	req := api.CreateAgentContextRequest{Name: "shop", Sources: []api.AgentContextSource{
		gitSource("code", "main"),
		{Name: "deps", Kind: api.AgentContextSourceDeps, Command: " npm ci ", Lockfiles: []string{"web/package-lock.json", "./package-lock.json", "package-lock.json"}},
		{Name: "docs", Kind: api.AgentContextSourcePackage, Package: "shop-docs@live"},
	}, Permissions: api.AgentContextPermissions{Deliveries: []string{"pr:agent/*", "branch:agent/*", "pr:agent/*"}}}
	got, err := agentcontext.NormalizeContext(req, 10)
	if err != nil {
		t.Fatal(err)
	}
	if got.Refresh != api.AgentContextRefreshPush {
		t.Fatalf("refresh = %q, want push", got.Refresh)
	}
	deps := got.Sources[1]
	if deps.In != "code" || deps.Command != "npm ci" || !reflect.DeepEqual(deps.Lockfiles, []string{"package-lock.json", "web/package-lock.json"}) {
		t.Fatalf("deps = %+v", deps)
	}
	if !reflect.DeepEqual(got.Permissions.Deliveries, []string{"branch:agent/*", "pr:agent/*"}) {
		t.Fatalf("deliveries = %v", got.Permissions.Deliveries)
	}
}

func TestNormalizeContextRejects(t *testing.T) {
	deps := api.AgentContextSource{Name: "deps", Kind: api.AgentContextSourceDeps, Command: "npm ci", Lockfiles: []string{"package-lock.json"}}
	cases := map[string]struct {
		req  api.CreateAgentContextRequest
		max  int
		code string
	}{
		"bad name":         {api.CreateAgentContextRequest{Name: "Shop", Sources: []api.AgentContextSource{gitSource("code", "main")}}, 10, "agent_context_invalid_name"},
		"no sources":       {api.CreateAgentContextRequest{Name: "shop"}, 10, "agent_context_invalid_source"},
		"too many":         {api.CreateAgentContextRequest{Name: "shop", Sources: []api.AgentContextSource{gitSource("a", "main"), gitSource("b", "main")}}, 1, "agent_context_too_many_sources"},
		"duplicate name":   {api.CreateAgentContextRequest{Name: "shop", Sources: []api.AgentContextSource{gitSource("a", "main"), gitSource("a", "dev")}}, 10, "agent_context_invalid_source"},
		"dynamic kind":     {api.CreateAgentContextRequest{Name: "shop", Sources: []api.AgentContextSource{{Name: "db", Kind: "database"}}}, 10, "agent_context_source_unsupported"},
		"unknown kind":     {api.CreateAgentContextRequest{Name: "shop", Sources: []api.AgentContextSource{{Name: "x", Kind: "svn"}}}, 10, "agent_context_invalid_source"},
		"bad repo":         {api.CreateAgentContextRequest{Name: "shop", Sources: []api.AgentContextSource{{Name: "c", Kind: "git", Repository: "shop", Ref: "main"}}}, 10, "agent_context_invalid_source"},
		"bad ref":          {api.CreateAgentContextRequest{Name: "shop", Sources: []api.AgentContextSource{gitSource("c", "../main")}}, 10, "agent_context_invalid_source"},
		"escaping path":    {api.CreateAgentContextRequest{Name: "shop", Sources: []api.AgentContextSource{{Name: "c", Kind: "git", Repository: "acme/shop", Ref: "main", Path: "../x"}}}, 10, "agent_context_invalid_source"},
		"deps without git": {api.CreateAgentContextRequest{Name: "shop", Sources: []api.AgentContextSource{deps}}, 10, "agent_context_invalid_source"},
		"deps two gits":    {api.CreateAgentContextRequest{Name: "shop", Sources: []api.AgentContextSource{gitSource("a", "main"), gitSource("b", "main"), deps}}, 10, "agent_context_invalid_source"},
		"deps no locks":    {api.CreateAgentContextRequest{Name: "shop", Sources: []api.AgentContextSource{gitSource("a", "main"), {Name: "d", Kind: "deps", Command: "npm ci"}}}, 10, "agent_context_invalid_source"},
		"git with command": {api.CreateAgentContextRequest{Name: "shop", Sources: []api.AgentContextSource{{Name: "c", Kind: "git", Repository: "acme/shop", Ref: "main", Command: "x"}}}, 10, "agent_context_invalid_source"},
		"bad package":      {api.CreateAgentContextRequest{Name: "shop", Sources: []api.AgentContextSource{{Name: "p", Kind: "package", Package: "docs"}}}, 10, "agent_context_invalid_source"},
		"bad delivery":     {api.CreateAgentContextRequest{Name: "shop", Sources: []api.AgentContextSource{gitSource("c", "main")}, Permissions: api.AgentContextPermissions{Deliveries: []string{"push:main"}}}, 10, "agent_context_invalid_permissions"},
		"bad refresh":      {api.CreateAgentContextRequest{Name: "shop", Refresh: "hourly", Sources: []api.AgentContextSource{gitSource("c", "main")}}, 10, "agent_context_invalid"},
		"long description": {api.CreateAgentContextRequest{Name: "shop", Description: strings.Repeat("x", 281), Sources: []api.AgentContextSource{gitSource("c", "main")}}, 10, "agent_context_invalid"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := agentcontext.NormalizeContext(tc.req, tc.max)
			var p *agentcontext.Problem
			if !errors.As(err, &p) || p.Code != tc.code {
				t.Fatalf("err = %v, want code %s", err, tc.code)
			}
		})
	}
}

func TestVersionDigestIgnoresHowACommitWasReached(t *testing.T) {
	a := []api.AgentContextRevision{{Source: "code", Kind: "git", Repository: "acme/shop", Ref: "main", Commit: sha, InstallationID: 1}}
	b := []api.AgentContextRevision{{Source: "code", Kind: "git", Repository: "acme/shop", Ref: sha, Commit: sha, InstallationID: 2}}
	if agentcontext.VersionDigest(a, "agent-base@sha256:1") != agentcontext.VersionDigest(b, "agent-base@sha256:1") {
		t.Fatal("same commit through a branch and a SHA must share a digest")
	}
	if agentcontext.VersionDigest(a, "agent-base@sha256:1") == agentcontext.VersionDigest(a, "agent-base@sha256:2") {
		t.Fatal("the base image must be part of the digest")
	}
	c := append([]api.AgentContextRevision(nil), a...)
	c = append(c, api.AgentContextRevision{Source: "deps", Kind: "deps", Command: "npm ci", In: "code", Lockfiles: []string{"package-lock.json"}})
	d := append([]api.AgentContextRevision(nil), a...)
	d = append(d, api.AgentContextRevision{Source: "deps", Kind: "deps", Command: "npm install", In: "code", Lockfiles: []string{"package-lock.json"}})
	if agentcontext.VersionDigest(c, "b") == agentcontext.VersionDigest(d, "b") {
		t.Fatal("the deps recipe must be part of the digest")
	}
	if a[0].Ref != "main" || a[0].InstallationID != 1 {
		t.Fatal("VersionDigest must not change its input")
	}
}
