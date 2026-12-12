// adr: 20261124075005 amendment 27
package mcpmanagement

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

// With fixture typed credentials the eval's act tool keeps type_secret and
// types them as vmmd does: the value (or the TOTP code) through the
// environment to type-secret's standard input, never in its argv; without
// any it offers neither type_secret nor request_help.
func TestDesktopEvalTypeSecret(t *testing.T) {
	type run struct {
		cmd []string
		env map[string]string
	}
	var runs []run
	exec := func(_ context.Context, _ string, cmd []string, env map[string]string, _ time.Duration, _ int) (DesktopExecResult, error) {
		runs = append(runs, run{cmd, env})
		return DesktopExecResult{Stdout: `{"typed":true,"name":"crm-password","site":"127.0.0.1","field":"password"}`}, nil
	}
	cs := connectDesktopEvalOpts(t, DesktopEvalOptions{Exec: exec, TypedCredentials: []DesktopEvalTypedCredential{
		{Name: "crm-password", Value: "s3cret-Pass", Sites: []string{"127.0.0.1"}},
		{Name: "crm-code", Value: "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ", Sites: []string{"127.0.0.1"}, TOTP: true},
	}})
	res, text := evalCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "gde-1", "action": "type_secret", "name": "crm-password"})
	if res.IsError || !strings.Contains(text, `"typed":true`) || len(runs) != 1 {
		t.Fatalf("type_secret: %s", text)
	}
	if r := runs[0]; r.env[desktopEvalSecretEnv] != "s3cret-Pass" || slices.ContainsFunc(r.cmd, func(a string) bool { return strings.Contains(a, "s3cret") }) ||
		!strings.Contains(strings.Join(r.cmd, " "), "type-secret") || !slices.Contains(r.cmd, "127.0.0.1") {
		t.Fatalf("type_secret ran %q with env %v", r.cmd, r.env)
	}
	if res, text = evalCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "gde-1", "action": "type_secret", "name": "crm-code"}); res.IsError {
		t.Fatalf("totp: %s", text)
	}
	if code := runs[1].env[desktopEvalSecretEnv]; len(code) != 6 || strings.Trim(code, "0123456789") != "" {
		t.Fatalf("totp typed %q", code)
	}
	for _, args := range []map[string]any{{"action": "type_secret", "name": "other"}, {"action": "request_help", "reason": "other"}} {
		args["sandbox_id"] = "gde-1"
		if res, _ := evalCall(t, cs, "gregale_act_sandbox_desktop", args); !res.IsError {
			t.Errorf("%v accepted", args)
		}
	}
	if len(runs) != 2 {
		t.Fatalf("refused calls ran: %v", runs[2:])
	}
}
