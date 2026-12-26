package main_test

import (
	"strings"
	"testing"
)

func TestAgentPackageGit(t *testing.T) {
	f := &fakeAgentContextAPI{}
	srv := f.serve(t)
	code, out := runAgentContextCLI(t, srv, "agent", "package", "git", "connect", "frontend", "--repo", "acme/shop", "--path", "ctx")
	if code != 0 || f.query != "acme/shop||ctx" || !strings.Contains(out, "frontend follows acme/shop@main:ctx (new versions are drafts)") ||
		!strings.Contains(out, "Synced abcdef012345 as version 3") {
		t.Fatalf("connect: %d %q (%s)", code, out, f.query)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "package", "git", "connect", "frontend", "--repo", "acme/shop", "--no-wait"); code != 0 || !strings.Contains(out, "A sync is pending") {
		t.Fatalf("connect --no-wait: %d %q", code, out)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "package", "git", "status", "frontend", "--json"); code != 0 || !strings.Contains(out, `"synced_version": 3`) && !strings.Contains(out, `"synced_version":3`) {
		t.Fatalf("status --json: %d %q", code, out)
	}
	if code, _ := runAgentContextCLI(t, srv, "agent", "package", "git", "sync", "broken"); code != 1 {
		t.Fatalf("a failed sync exits %d", code)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "package", "git", "disconnect", "frontend"); code != 0 || !strings.Contains(out, "its versions stay") {
		t.Fatalf("disconnect: %d %q", code, out)
	}
	if code, _ := runAgentContextCLI(t, srv, "agent", "package", "git", "connect", "frontend"); code != 1 {
		t.Fatalf("connect without --repo: %d", code)
	}
}

func TestAgentContextBindToAHostedAgent(t *testing.T) {
	f := &fakeAgentContextAPI{}
	srv := f.serve(t)
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "bind", "frontend@live", "--agent", "pr-triage"); code != 0 || !strings.Contains(out, "agent pr-triage now gets frontend@live") {
		t.Fatalf("bind: %d %q", code, out)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "unbind", "--agent", "pr-triage"); code != 0 || !strings.Contains(out, "no longer gets") {
		t.Fatalf("unbind: %d %q", code, out)
	}
	for _, args := range [][]string{{"--agent", "pr-triage", "--app", "web"}, {"--app", "web"}, {}} {
		if code, _ := runAgentContextCLI(t, srv, append([]string{"agent", "context", "bind", "frontend@live"}, args...)...); code != 1 {
			t.Errorf("bind %v = %d, want a usage error", args, code)
		}
	}
}

func TestAgentPackageSemantic(t *testing.T) {
	f := &fakeAgentContextAPI{}
	srv := f.serve(t)
	if code, out := runAgentContextCLI(t, srv, "agent", "package", "semantic", "enable", "frontend", "--integration", "int-1", "--model", "embedder"); code != 0 ||
		f.query != "int-1|embedder" || !strings.Contains(out, "0 of 3 files") {
		t.Fatalf("enable: %d %q (%s)", code, out, f.query)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "package", "semantic", "status", "frontend"); code != 1 || !strings.Contains(out, "2 of 3 files") || !strings.Contains(out, "call_failed") {
		t.Fatalf("status with a failure: %d %q", code, out)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "package", "semantic", "disable", "frontend"); code != 0 || f.query != "deleted" || !strings.Contains(out, "keywords only") {
		t.Fatalf("disable: %d %q", code, out)
	}
	for _, args := range [][]string{{"enable", "frontend"}, {"enable", "frontend", "--model", "m"}, {"bogus", "frontend"}, {"status"}} {
		if code, _ := runAgentContextCLI(t, srv, append([]string{"agent", "package", "semantic"}, args...)...); code != 1 {
			t.Errorf("%v exits %d", args, code)
		}
	}
}
