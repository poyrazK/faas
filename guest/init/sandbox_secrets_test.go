package main

// adr: 20261129120000 §1 — the session's secrets reach every later command
// under the session env and the command's own env; resetting them after a
// resume replaces them; the answer names them, never their values; only vmmd
// may send them.

import (
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxSessionSecrets(t *testing.T) {
	f := newSandboxFixture(t)
	call := func(req sandboxproto.Request) *callResult {
		return f.call(t, req, nil, nil)
	}
	printed := func(env map[string]string) string {
		req := execReq("sh", "-c", `printf '%s|%s|%s' "$API_KEY" "$MODE" "$DB"`)
		req.Env = env
		r := call(req)
		r.decode(t, &sandboxproto.ExecResult{})
		return r.stdout.String()
	}
	var res sandboxproto.SessionEnvResult
	r := call(sandboxproto.Request{Op: sandboxproto.OpSessionSecrets, Secrets: map[string]string{"API_KEY": "sk-1", "MODE": "secret", "DB": "pg"}})
	r.decode(t, &res)
	if !slices.Equal(res.Names, []string{"API_KEY", "DB", "MODE"}) || strings.Contains(string(r.raw), "sk-1") {
		t.Fatalf("answer %v / %s", res.Names, r.raw)
	}
	if got := printed(nil); got != "sk-1|secret|pg" {
		t.Fatalf("a command saw %q", got)
	}
	call(sandboxproto.Request{Op: sandboxproto.OpSessionEnv, Env: map[string]string{"MODE": "session"}}).decode(t, &res)
	if got := printed(map[string]string{"DB": "command"}); got != "sk-1|session|command" {
		t.Fatalf("layering: a command saw %q", got)
	}
	// Clearing the session env keeps the secrets.
	call(sandboxproto.Request{Op: sandboxproto.OpSessionEnv, Env: map[string]string{}}).decode(t, &res)
	if got := printed(nil); got != "sk-1|secret|pg" {
		t.Fatalf("after clearing the env, a command saw %q", got)
	}
	// vmmd delivers them again after a resume; the new set replaces the old.
	call(sandboxproto.Request{Op: sandboxproto.OpSessionSecrets, Secrets: map[string]string{"API_KEY": "sk-2"}}).decode(t, &res)
	if got := printed(nil); got != "sk-2||" {
		t.Fatalf("after a new delivery, a command saw %q", got)
	}
	if !sandboxproto.IsHostOnly(sandboxproto.OpSessionSecrets) {
		t.Fatal("callers may send session_secrets")
	}
	bad := sandboxproto.Request{Op: sandboxproto.OpSessionSecrets, Secrets: map[string]string{"A B": "x"}}
	if err := bad.Validate(); err == nil {
		t.Fatal("a bad name passed")
	}
}
