package main_test

import (
	"os"
	"path/filepath"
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

func TestAgentPackageGitChecks(t *testing.T) {
	f := &fakeAgentContextAPI{}
	srv := f.serve(t)
	file := filepath.Join(t.TempDir(), "suite.yaml")
	if err := os.WriteFile(file, []byte("checkpoint: base\nrun: [./agent.sh]\ntasks:\n  - {name: dialog, prompt: Add a dialog.}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	set := []string{"agent", "package", "git", "checks", "set", "frontend", "--file", file}
	code, out := runAgentContextCLI(t, srv, append(set, "--max-cost", "2.50")...)
	if code != 0 || !strings.Contains(out, "1 tasks x 3 trials") || !strings.Contains(out, "may use $2.50") || !strings.Contains(out, "failure    #12@abcdef0  50% passed") {
		t.Fatalf("set: %d %q", code, out)
	}
	for _, bad := range []string{"0", "0.001", "1000000", "x"} {
		if code, _ := runAgentContextCLI(t, srv, append(set, "--max-cost", bad)...); code != 1 {
			t.Errorf("--max-cost %s = %d, want an error", bad, code)
		}
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "package", "git", "checks", "show", "frontend", "c-1"); code != 0 ||
		!strings.Contains(out, "acme/shop#12@abcdef0") || !strings.Contains(out, "after   failed    dialog") {
		t.Fatalf("show: %d %q", code, out)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "package", "git", "checks", "off", "frontend"); code != 0 || !strings.Contains(out, "no longer get a check") {
		t.Fatalf("off: %d %q", code, out)
	}
	for _, args := range [][]string{{}, {"show"}, {"set", "frontend"}, {"off", "frontend", "extra"}} {
		if code, _ := runAgentContextCLI(t, srv, append([]string{"agent", "package", "git", "checks"}, args...)...); code != 1 {
			t.Errorf("checks %v = %d, want a usage error", args, code)
		}
	}
}
