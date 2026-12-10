// adr: 20261117065818 §2 — a browser session in web mode announces actions
// at boot; each action runs gregale-browser act with its validated fields
// as flags and its one value after --, and its end comes back on the
// session's stream. A session that takes no actions answers one with an
// error.

package vmmdgrpc_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
)

func browserStart(browser bool) *vmmdpb.RunSandboxRequest {
	r := sandboxRunStart()
	if browser {
		r.GetStart().Browser, r.GetStart().NetworkMode = true, api.SandboxNetworkWeb
	}
	return r
}

func action(id string, mutate func(*vmmdpb.RunSandboxAction)) *vmmdpb.RunSandboxRequest {
	a := &vmmdpb.RunSandboxAction{ActionId: id, Kind: "navigate", Url: "https://example.com/", MaxChars: 4000, TimeoutMs: 30_000,
		MaxOutputBytes: int64(api.SandboxTaskOutputMaxBytes)}
	if mutate != nil {
		mutate(a)
	}
	return &vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Action{Action: a}}
}

func TestRunSandboxRunsBrowserActions(t *testing.T) {
	vmm := &taskVMM{sandboxRunVMM: newSandboxRunVMM()}
	cli := newSandboxRunClient(t, vmm, true)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	stream, err := cli.RunSandbox(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(browserStart(true)); err != nil {
		t.Fatal(err)
	}
	booted := recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetBooted() != nil })
	if !booted.GetBooted().GetActions() {
		t.Fatal("a browser session in web mode did not announce actions")
	}
	for _, tc := range []struct {
		id     string
		mutate func(*vmmdpb.RunSandboxAction)
		argv   []string
		err    string
	}{
		{id: "nav", argv: []string{"gregale-browser", "act", "navigate", "--max-chars", "4000", "--timeout", "30", "--", "https://example.com/"}},
		{id: "type", mutate: func(a *vmmdpb.RunSandboxAction) { a.Kind, a.Ref, a.Text, a.Submit = "type", 3, "--rm -rf; $(x)", true },
			argv: []string{"gregale-browser", "act", "type", "--max-chars", "4000", "--timeout", "30", "--ref", "3", "--submit", "--", "--rm -rf; $(x)"}},
		{id: "press", mutate: func(a *vmmdpb.RunSandboxAction) { a.Kind, a.Key = "press", "PageDown" },
			argv: []string{"gregale-browser", "act", "press", "--max-chars", "4000", "--timeout", "30", "--key", "PageDown"}},
		{id: "scroll", mutate: func(a *vmmdpb.RunSandboxAction) { a.Kind, a.Direction = "scroll", "up" },
			argv: []string{"gregale-browser", "act", "scroll", "--max-chars", "4000", "--timeout", "30", "--direction", "up"}},
		{id: "0b6f8c1e-4d2a-4c3b-9f00-1234567890ab", mutate: func(a *vmmdpb.RunSandboxAction) { a.Kind, a.Screenshot = "snapshot", true },
			argv: []string{"gregale-browser", "act", "snapshot", "--max-chars", "4000", "--timeout", "30", "--screenshot",
				"/workspace/.gregale-screenshot-0b6f8c1e-4d2a-4c3b-9f00-1234567890ab.jpg"}},
		{id: "not-a-uuid", mutate: func(a *vmmdpb.RunSandboxAction) { a.Screenshot = true }, err: "UUID"},
		{id: "private", mutate: func(a *vmmdpb.RunSandboxAction) { a.Url = "http://10.0.0.1/" }, err: "url"},
		{id: "no-ref", mutate: func(a *vmmdpb.RunSandboxAction) { a.Kind = "click" }, err: "ref"},
		{id: "key", mutate: func(a *vmmdpb.RunSandboxAction) { a.Kind, a.Key = "press", "F12" }, err: "key"},
		{id: "kind", mutate: func(a *vmmdpb.RunSandboxAction) { a.Kind = "eval" }, err: "kind"},
		{id: "long", mutate: func(a *vmmdpb.RunSandboxAction) {
			a.Kind, a.Ref, a.Text = "type", 1, strings.Repeat("x", api.SandboxBrowserTypeMaxChars+1)
		}, err: "text"},
		{id: "slow", mutate: func(a *vmmdpb.RunSandboxAction) { a.TimeoutMs = 31_000 }, err: "timeout"},
		// ADR-20261128180713 §3: the new kinds.
		{id: "select", mutate: func(a *vmmdpb.RunSandboxAction) { a.Kind, a.Ref, a.Values = "select", 2, []string{"--x", "Red; rm"} },
			argv: []string{"gregale-browser", "act", "select", "--max-chars", "4000", "--timeout", "30", "--ref", "2", "--", "--x", "Red; rm"}},
		{id: "select-none", mutate: func(a *vmmdpb.RunSandboxAction) { a.Kind, a.Ref = "select", 2 }, err: "values"},
		{id: "hover", mutate: func(a *vmmdpb.RunSandboxAction) { a.Kind, a.Ref = "hover", 7 },
			argv: []string{"gregale-browser", "act", "hover", "--max-chars", "4000", "--timeout", "30", "--ref", "7"}},
		{id: "wait-text", mutate: func(a *vmmdpb.RunSandboxAction) { a.Kind, a.WaitFor, a.Text = "wait", "text", "Signed in" },
			argv: []string{"gregale-browser", "act", "wait", "--max-chars", "4000", "--timeout", "30", "--for", "text", "--", "Signed in"}},
		{id: "wait-gone", mutate: func(a *vmmdpb.RunSandboxAction) { a.Kind, a.WaitFor, a.Ref = "wait", "ref_gone", 4 },
			argv: []string{"gregale-browser", "act", "wait", "--max-chars", "4000", "--timeout", "30", "--for", "ref_gone", "--ref", "4"}},
		{id: "wait-ms", mutate: func(a *vmmdpb.RunSandboxAction) { a.Kind, a.WaitFor, a.WaitMs = "wait", "ms", 1500 },
			argv: []string{"gregale-browser", "act", "wait", "--max-chars", "4000", "--timeout", "30", "--for", "ms", "--ms", "1500"}},
		{id: "wait-long", mutate: func(a *vmmdpb.RunSandboxAction) { a.Kind, a.WaitFor, a.WaitMs = "wait", "ms", 31_000 }, err: "wait_ms"},
		{id: "wait-what", mutate: func(a *vmmdpb.RunSandboxAction) { a.Kind, a.WaitFor = "wait", "script" }, err: "wait_for"},
		{id: "upload", mutate: func(a *vmmdpb.RunSandboxAction) {
			a.Kind, a.Ref, a.Paths = "upload", 5, []string{"/workspace/cv.pdf", "/workspace/a b/photo.jpg"}
		}, argv: []string{"gregale-browser", "act", "upload", "--max-chars", "4000", "--timeout", "30", "--ref", "5", "--",
			"/workspace/cv.pdf", "/workspace/a b/photo.jpg"}},
		{id: "upload-escape", mutate: func(a *vmmdpb.RunSandboxAction) {
			a.Kind, a.Ref, a.Paths = "upload", 5, []string{"/workspace/../etc/shadow"}
		},
			err: "path"},
		{id: "upload-outside", mutate: func(a *vmmdpb.RunSandboxAction) { a.Kind, a.Ref, a.Paths = "upload", 5, []string{"/etc/passwd"} },
			err: "path"},
		{id: "tab-open", mutate: func(a *vmmdpb.RunSandboxAction) { a.Kind = "tab_open" },
			argv: []string{"gregale-browser", "act", "tab_open", "--max-chars", "4000", "--timeout", "30", "--", "https://example.com/"}},
		{id: "tab-switch", mutate: func(a *vmmdpb.RunSandboxAction) { a.Kind, a.Tab = "tab_switch", 2 },
			argv: []string{"gregale-browser", "act", "tab_switch", "--max-chars", "4000", "--timeout", "30", "--tab", "2"}},
		{id: "tab-range", mutate: func(a *vmmdpb.RunSandboxAction) { a.Kind, a.Tab = "tab_close", int32(api.SandboxBrowserTabsMax+1) }, err: "tab"},
		{id: "loopback-in-web", mutate: func(a *vmmdpb.RunSandboxAction) { a.Url = "http://localhost:3000/" }, err: "url"},
	} {
		vmm.tmu.Lock()
		vmm.argv = nil
		vmm.tmu.Unlock()
		if err := stream.Send(action(tc.id, tc.mutate)); err != nil {
			t.Fatal(err)
		}
		ev := recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetActionDone() != nil })
		done := ev.GetActionDone()
		if done.GetActionId() != tc.id {
			t.Fatalf("%s: done for %q", tc.id, done.GetActionId())
		}
		vmm.tmu.Lock()
		argv := vmm.argv
		vmm.tmu.Unlock()
		if tc.err != "" {
			if done.GetExitCode() != -1 || !strings.Contains(done.GetError(), tc.err) || argv != nil {
				t.Fatalf("%s: done = %+v, ran %q", tc.id, done, argv)
			}
			continue
		}
		if done.GetExitCode() != 0 || string(done.GetOutput()) != `{"title":"E"}` || !slices.Equal(argv, tc.argv) {
			t.Fatalf("%s: done = %+v, ran %q", tc.id, done, argv)
		}
	}
}

// adr: 20261128180713 §3 — a browser session outside web mode takes
// actions on the pages it serves itself: loopback URLs only.
func TestRunSandboxActionsOutsideWebModeStayOnLoopback(t *testing.T) {
	vmm := &taskVMM{sandboxRunVMM: newSandboxRunVMM()}
	cli := newSandboxRunClient(t, vmm, true)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	stream, err := cli.RunSandbox(ctx)
	if err != nil {
		t.Fatal(err)
	}
	start := browserStart(true)
	start.GetStart().NetworkMode = api.SandboxNetworkNone
	if err := stream.Send(start); err != nil {
		t.Fatal(err)
	}
	if booted := recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetBooted() != nil }); !booted.GetBooted().GetActions() {
		t.Fatal("a browser session in none mode did not announce actions")
	}
	for _, tc := range []struct {
		url string
		ok  bool
	}{
		{"http://localhost:3000/app", true},
		{"http://127.0.0.1/", true},
		{"https://example.com/", false},
		{"http://localhost:9222/json", false},
		{"http://localhost:9223/", false},
		{"http://localhost:2774/", false},
	} {
		vmm.tmu.Lock()
		vmm.argv = nil
		vmm.tmu.Unlock()
		if err := stream.Send(action("n", func(a *vmmdpb.RunSandboxAction) { a.Url = tc.url })); err != nil {
			t.Fatal(err)
		}
		done := recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetActionDone() != nil }).GetActionDone()
		if ok := done.GetExitCode() == 0; ok != tc.ok {
			t.Fatalf("%s: done = %+v, want ok=%v", tc.url, done, tc.ok)
		}
	}
}

func TestRunSandboxRefusesActionsOutsideBrowserSessions(t *testing.T) {
	vmm := &taskVMM{sandboxRunVMM: newSandboxRunVMM()}
	cli := newSandboxRunClient(t, vmm, true)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	stream, err := cli.RunSandbox(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(browserStart(false)); err != nil {
		t.Fatal(err)
	}
	// ADR-20261207200000 §2: a plain session takes gregale_sandbox's exec
	// kinds, so it announces actions, but it still refuses browser ones.
	if booted := recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetBooted() != nil }); !booted.GetBooted().GetActions() {
		t.Fatal("a plain session did not announce actions")
	}
	if err := stream.Send(action("a", nil)); err != nil {
		t.Fatal(err)
	}
	done := recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetActionDone() != nil }).GetActionDone()
	if done.GetExitCode() != -1 || done.GetError() == "" {
		t.Fatalf("done = %+v", done)
	}
	vmm.tmu.Lock()
	defer vmm.tmu.Unlock()
	if vmm.argv != nil {
		t.Fatalf("a plain session ran %q", vmm.argv)
	}
}
