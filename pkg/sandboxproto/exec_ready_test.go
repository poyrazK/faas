package sandboxproto_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxExecReadyValidation(t *testing.T) {
	const handle = "c0123456789abcdef"
	check := api.SandboxCommandReadyRequest{Port: 3000}
	req := sandboxproto.Request{Op: sandboxproto.OpExecReady, Handle: handle, Ready: &check}
	for _, path := range []string{"", "/", "/health", "/live/π"} {
		check.Path = path
		if err := req.Validate(); err != nil {
			t.Fatalf("path %q: %v", path, err)
		}
	}
	for _, path := range []string{"health", "//other", "https://other", "/a?b", "/a#b", "/%2f", "/a b", "/\\", "/\n", "/\xff", "/" + strings.Repeat("x", 1024)} {
		check.Path = path
		if req.Validate() == nil {
			t.Errorf("allowed path %q", path)
		}
	}
	check.Path = ""
	for _, port := range append([]int{-1, 0, 65536, api.SandboxBrowserLivePort, api.SandboxBrowserCDPPort, api.SandboxBrowserCDPPort - 1,
		api.SandboxDesktopViewPort, sandboxproto.DockerMirrorGuestPort}, api.SandboxReservedPorts...) {
		check.Port = port
		if req.Validate() == nil {
			t.Errorf("allowed port %d", port)
		}
	}
	check = api.SandboxCommandReadyRequest{Port: 3000}
	for _, bad := range []sandboxproto.Request{
		{Op: sandboxproto.OpExecReady, Handle: handle},
		{Op: sandboxproto.OpExecReady, Handle: "c../", Ready: &check},
		{Op: sandboxproto.OpExecReady, Handle: handle, Ready: &check, Port: 2773},
		{Op: sandboxproto.OpExecList, Ready: &check},
	} {
		if bad.Validate() == nil {
			t.Errorf("accepted malformed request %+v", bad)
		}
	}
	for _, bad := range []api.SandboxCommandReadyRequest{
		{Port: 80, ExpectedStatus: 200}, {Port: 80, Path: "/", ExpectedStatus: 101},
		{Port: 80, Path: "/", ExpectedStatus: 600}, {Port: 80, TimeoutMillis: -1},
		{Port: 80, TimeoutMillis: api.SandboxReadyMaxTimeoutMillis + 1},
	} {
		check = bad
		if req.Validate() == nil {
			t.Errorf("accepted invalid check %+v", bad)
		}
	}
}
