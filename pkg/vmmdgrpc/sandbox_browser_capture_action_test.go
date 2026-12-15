// adr: 20261206083500 §4 — a capture read runs gregale-browser act with its
// fields as flags it takes, network's URL filter one value after "--", and
// never with a screenshot.

package vmmdgrpc_test

import (
	"slices"
	"strings"
	"testing"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
)

func captureAction(kind string, c *vmmdpb.RunSandboxCaptureRead) *vmmdpb.RunSandboxAction {
	return &vmmdpb.RunSandboxAction{ActionId: desktopActionID, Kind: kind, Capture: c, TimeoutMs: 30_000, MaxOutputBytes: 4096, MaxChars: 4000}
}

func TestCaptureActionCommands(t *testing.T) {
	web := fcvm.SandboxWakeRequest{Plan: api.PlanPro, Network: api.SandboxNetworkWeb, Browser: true}
	head := func(kind string) []string {
		return []string{"gregale-browser", "act", kind, "--max-chars", "4000", "--timeout", "30"}
	}
	for _, tc := range []struct {
		name string
		a    *vmmdpb.RunSandboxAction
		want []string
	}{
		{"network", captureAction("network", &vmmdpb.RunSandboxCaptureRead{Limit: 20, After: 5, ErrorsOnly: true, UrlContains: "--path"}),
			append(head("network"), "--after", "5", "--limit", "20", "--errors", "--", "--path")},
		{"network without fields", captureAction("network", nil), append(head("network"), "--after", "0")},
		{"console", captureAction("console", &vmmdpb.RunSandboxCaptureRead{Level: "error", After: 2}),
			append(head("console"), "--after", "2", "--level", "error")},
		{"network_body", captureAction("network_body", &vmmdpb.RunSandboxCaptureRead{Entry: 9}), append(head("network_body"), "--entry", "9")},
		{"har", captureAction("har", &vmmdpb.RunSandboxCaptureRead{Path: "/workspace/x.har"}), append(head("har"), "--path", "/workspace/x.har")},
		{"har to the default path", captureAction("har", nil), head("har")},
	} {
		argv, problem := vmmdgrpc.SessionActionCommand(tc.a, web)
		if problem != "" || !slices.Equal(argv, tc.want) {
			t.Errorf("%s = %q %q, want %q", tc.name, argv, problem, tc.want)
		}
	}
	shot := captureAction("network", nil)
	shot.Screenshot = true
	for _, tc := range []struct {
		name string
		a    *vmmdpb.RunSandboxAction
		want string
	}{
		{"a screenshot", shot, "takes no screenshot"},
		{"a limit over the cap", captureAction("network", &vmmdpb.RunSandboxCaptureRead{Limit: 501}), "limit must be"},
		{"a negative after", captureAction("console", &vmmdpb.RunSandboxCaptureRead{After: -1}), "after must be"},
		{"a level not in the set", captureAction("console", &vmmdpb.RunSandboxCaptureRead{Level: "debug; rm"}), "level must be"},
		{"a body without its entry", captureAction("network_body", nil), "needs the entry"},
		{"a har outside the workspace", captureAction("har", &vmmdpb.RunSandboxCaptureRead{Path: "/etc/x.har"}), "path must be"},
		{"a har that is not .har", captureAction("har", &vmmdpb.RunSandboxCaptureRead{Path: "/workspace/x.sh"}), "path must be"},
		{"a URL filter with a NUL", captureAction("network", &vmmdpb.RunSandboxCaptureRead{UrlContains: "a\x00"}), "url_contains"},
		{"a desktop session", captureAction("network", nil), "no browser actions"},
	} {
		wake := web
		if tc.name == "a desktop session" {
			wake = desktopWake()
		}
		if argv, problem := vmmdgrpc.SessionActionCommand(tc.a, wake); !strings.Contains(problem, tc.want) {
			t.Errorf("%s: %q %q, want a refusal naming %q", tc.name, argv, problem, tc.want)
		}
	}
}
