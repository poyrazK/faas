// adr: 20261207200000 §2–§3 — exec session actions are checked against the
// plan's limits in one place, which apid and vmmd both apply.
package api_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestValidateSandboxExecAction(t *testing.T) {
	pro := api.PlanPro
	limit := api.SandboxExecActionTimeoutSec[pro.PlanIndex()]
	for _, tc := range []struct {
		name string
		kind string
		a    api.SandboxExecAction
		want string
	}{
		{"argv", "exec", api.SandboxExecAction{Argv: []string{"ls", "-la"}, Workdir: "/workspace", Env: map[string]string{"A_1": "x"}, TimeoutS: limit}, ""},
		{"shell", "exec", api.SandboxExecAction{Shell: "echo hi | wc -c"}, ""},
		{"checkpoint", api.SandboxExecActionCheckpoint, api.SandboxExecAction{}, ""},
		{"checkpoint path", api.SandboxExecActionCheckpoint, api.SandboxExecAction{Path: "src"}, "checkpoint takes only session_id"},
		{"checkpoint command", api.SandboxExecActionCheckpoint, api.SandboxExecAction{Shell: "echo hi"}, "checkpoint takes only session_id"},
		{"neither", "exec", api.SandboxExecAction{}, "exec needs argv or shell"},
		{"both", "exec", api.SandboxExecAction{Argv: []string{"ls"}, Shell: "ls"}, "exec needs argv or shell"},
		{"empty command", "exec", api.SandboxExecAction{Argv: []string{""}}, "argv must have"},
		{"NUL", "exec", api.SandboxExecAction{Shell: "a\x00b"}, "shell must be UTF-8"},
		{"timeout over", "exec", api.SandboxExecAction{Shell: "ls", TimeoutS: limit + 1}, "timeout_s must be"},
		{"negative timeout", "exec", api.SandboxExecAction{Shell: "ls", TimeoutS: -1}, "timeout_s must be"},
		{"env name", "exec", api.SandboxExecAction{Shell: "ls", Env: map[string]string{"A-B": "x"}}, "env names"},
		{"path on exec", "exec", api.SandboxExecAction{Shell: "ls", Path: "x"}, "exec takes argv or shell"},
		{"read", "file_read", api.SandboxExecAction{Path: "/workspace/a.txt"}, ""},
		{"read no path", "file_read", api.SandboxExecAction{}, "file_read needs a path"},
		{"read with shell", "file_read", api.SandboxExecAction{Path: "a", Shell: "ls"}, "file_read takes a path"},
		{"write", "file_write", api.SandboxExecAction{Path: "a", Content: []byte("x"), Mode: 0o644}, ""},
		{"write too large", "file_write", api.SandboxExecAction{Path: "a", Content: make([]byte, api.SandboxExecWriteMaxBytes+1)}, "content is at most"},
		{"write setuid", "file_write", api.SandboxExecAction{Path: "a", Mode: 0o4755}, "mode must be permission bits"},
		{"list root", "file_list", api.SandboxExecAction{}, ""},
		{"list deep", "file_list", api.SandboxExecAction{Depth: api.SandboxExecListDepthMax + 1}, "depth must be"},
		{"long path", "file_list", api.SandboxExecAction{Path: strings.Repeat("a", api.SandboxExecPathMaxBytes+1)}, "path must be"},
		{"unknown", "navigate", api.SandboxExecAction{}, "unknown exec session action"},
	} {
		got := api.ValidateSandboxExecAction(pro, tc.kind, tc.a)
		if tc.want == "" && got != "" || tc.want != "" && !strings.HasPrefix(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	if got := api.ValidateSandboxExecAction(api.PlanFree, "exec", api.SandboxExecAction{Shell: "ls", TimeoutS: 1}); got == "" {
		t.Error("Free has no exec sessions, so any timeout is over its limit")
	}
}

func TestSandboxExecTimeout(t *testing.T) {
	pro := api.PlanPro
	if got := api.SandboxExecTimeout(pro, api.SandboxExecActionCheckpoint, 0); got != api.SandboxPersistTimeoutSec {
		t.Fatalf("checkpoint timeout = %d", got)
	}
	limit := api.SandboxExecActionTimeoutSec[pro.PlanIndex()]
	if got := api.SandboxExecTimeout(pro, "exec", 0); got != limit {
		t.Fatalf("default = %d", got)
	}
	if got := api.SandboxExecTimeout(pro, "exec", 7); got != 7 {
		t.Fatalf("own = %d", got)
	}
	if got := api.SandboxExecTimeout(pro, "file_read", 0); got != api.SandboxBrowserActionTimeoutSec[pro.PlanIndex()] {
		t.Fatalf("file = %d", got)
	}
	if got := (api.SandboxExecAction{Shell: "a b"}).Command(); strings.Join(got, "|") != "sh|-c|a b" {
		t.Fatalf("shell command %q", got)
	}
}
