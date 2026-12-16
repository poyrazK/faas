// adr: 20261210083758 §2 — an extract action reaches gregale-browser act
// with only its selector, as base64; a screenshot on extract, a selector on
// another kind and a selector with a control character are refused.

package vmmdgrpc_test

import (
	"encoding/base64"
	"slices"
	"strings"
	"testing"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
)

func extractAction(selector string) *vmmdpb.RunSandboxAction {
	return &vmmdpb.RunSandboxAction{ActionId: desktopActionID, Kind: api.SandboxBrowserActionExtract, ExtractSelector: selector,
		TimeoutMs: 30_000, MaxOutputBytes: 4096, MaxChars: 4000}
}

func TestExtractActionCommands(t *testing.T) {
	web := fcvm.SandboxWakeRequest{Plan: api.PlanPro, Network: api.SandboxNetworkWeb, Browser: true}
	head := []string{"gregale-browser", "act", "extract", "--max-chars", "4000", "--timeout", "30"}
	sel := `main [data-x="--path"]`
	for _, tc := range []struct {
		name string
		a    *vmmdpb.RunSandboxAction
		want []string
	}{
		{"the whole page", extractAction(""), head},
		{"a selector", extractAction(sel), append(slices.Clone(head), "--selector-b64", base64.StdEncoding.EncodeToString([]byte(sel)))},
	} {
		argv, problem := vmmdgrpc.SessionActionCommand(tc.a, web)
		if problem != "" || !slices.Equal(argv, tc.want) {
			t.Errorf("%s = %q %q, want %q", tc.name, argv, problem, tc.want)
		}
	}
	shot := extractAction("")
	shot.Screenshot = true
	onClick := &vmmdpb.RunSandboxAction{ActionId: desktopActionID, Kind: "click", Ref: 2, ExtractSelector: "main", TimeoutMs: 30_000,
		MaxOutputBytes: 4096, MaxChars: 4000}
	for _, tc := range []struct {
		name string
		a    *vmmdpb.RunSandboxAction
		want string
	}{
		{"a screenshot", shot, "takes no screenshot"},
		{"a selector on click", onClick, "takes no extract selector"},
		{"a control character", extractAction("main\nnav"), "printable"},
	} {
		if _, problem := vmmdgrpc.SessionActionCommand(tc.a, web); !strings.Contains(problem, tc.want) {
			t.Errorf("%s: problem %q, want %q", tc.name, problem, tc.want)
		}
	}
}
