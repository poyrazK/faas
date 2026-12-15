// adr: 20261214102716 §3 — a live request-rules change reaches gregale-browser
// act request_rules as --revision and base64 JSON, a read as --get; rules
// bytes on another kind, a screenshot and an invalid list are refused.

package vmmdgrpc_test

import (
	"encoding/base64"
	"slices"
	"testing"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
)

func TestRequestRulesActionCommand(t *testing.T) {
	web := fcvm.SandboxWakeRequest{Plan: api.PlanPro, Network: api.SandboxNetworkWeb, Browser: true}
	rr := func(body string) *vmmdpb.RunSandboxAction {
		return formAction(api.SandboxBrowserActionRequestRules, func(a *vmmdpb.RunSandboxAction) { a.RequestRules = []byte(body) })
	}
	head := []string{"gregale-browser", "act", "request_rules", "--max-chars", "4000", "--timeout", "30"}
	rules := `[{"id":"png","url":"**/*.png","action":"block"}]`
	for _, tc := range []struct {
		name string
		a    *vmmdpb.RunSandboxAction
		want []string
	}{
		{"a read", rr(`{"get":true}`), append(slices.Clone(head), "--get")},
		{"a set", rr(`{"revision":3,"rules":` + rules + `}`),
			append(slices.Clone(head), "--revision", "3", "--rules-b64", base64.StdEncoding.EncodeToString([]byte(rules)))},
		{"a clear", rr(`{"revision":4}`),
			append(slices.Clone(head), "--revision", "4", "--rules-b64", base64.StdEncoding.EncodeToString([]byte("[]")))},
		{"a resync", rr(`{"revision":2,"rules":` + rules + `,"resync":true}`),
			append(slices.Clone(head), "--revision", "2", "--rules-b64", base64.StdEncoding.EncodeToString([]byte(rules)), "--resync")},
	} {
		argv, problem := vmmdgrpc.SessionActionCommand(tc.a, web)
		if problem != "" || !slices.Equal(argv, tc.want) {
			t.Errorf("%s = %q %q, want %q", tc.name, argv, problem, tc.want)
		}
	}
	screenshot := rr(`{"get":true}`)
	screenshot.Screenshot = true
	onClick := formAction("click", func(a *vmmdpb.RunSandboxAction) { a.Ref, a.RequestRules = 2, []byte(`{"get":true}`) })
	for _, tc := range []struct {
		name string
		a    *vmmdpb.RunSandboxAction
	}{
		{"no body", rr(``)},
		{"not JSON", rr(`--revision`)},
		{"a bad action", rr(`{"revision":1,"rules":[{"id":"x","url":"**","action":"explode"}]}`)},
		{"a preset that blocks everything", rr(`{"revision":1,"rules":[{"id":"preset","action":"block"}]}`)},
		{"a screenshot", screenshot},
		{"rules on a click", onClick},
	} {
		if argv, problem := vmmdgrpc.SessionActionCommand(tc.a, web); problem == "" {
			t.Errorf("%s = %q, want a refusal", tc.name, argv)
		}
	}
}
