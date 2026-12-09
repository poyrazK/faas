// adr: 20261207161113 §3 — a docker session asks guest-init to start its
// engine before any template or browser command runs, and a refusal ends
// the boot with what the guest said.
package fcvm

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// dockerGuestVMM answers docker_start like guest-init (or refuses it) and
// records every op.
type dockerGuestVMM struct {
	*fakeVMM
	mu      sync.Mutex
	ops     []string
	mirror  []bool
	refusal *sandboxproto.GuestError
}

func (v *dockerGuestVMM) DialSandbox(ctx context.Context, _ string) (net.Conn, error) {
	host, guest := net.Pipe()
	go func() {
		_ = sandboxproto.Serve(context.WithoutCancel(ctx), guest, func(_ context.Context, req sandboxproto.Request, _ *sandboxproto.Call) (any, error) {
			v.mu.Lock()
			defer v.mu.Unlock()
			v.ops = append(v.ops, req.Op)
			if req.Op == sandboxproto.OpDockerStart {
				v.mirror = append(v.mirror, req.RegistryMirror)
				if v.refusal != nil {
					return nil, v.refusal
				}
				return sandboxproto.DockerStartResult{Version: "29.10.1"}, nil
			}
			return struct{}{}, nil
		})
	}()
	return host, nil
}

func (v *dockerGuestVMM) seen() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.Clone(v.ops)
}

func TestDockerSessionStartsDockerBeforeItsCommands(t *testing.T) {
	vmm := &dockerGuestVMM{fakeVMM: &fakeVMM{}}
	m := newTestManager(&fakeInputRunner{}, vmm)
	req := browserWake("sbx-docker")
	req.Docker = true
	if _, err := m.WakeSandbox(t.Context(), req); err != nil {
		t.Fatalf("WakeSandbox: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), "sbx-docker") })
	ops := vmm.seen()
	docker, template := slices.Index(ops, sandboxproto.OpDockerStart), slices.Index(ops, sandboxproto.OpTemplateStart)
	if docker < 0 || template < 0 || docker > template {
		t.Fatalf("ops %v; want docker_start before template_start", ops)
	}
}

func TestDockerSessionWithoutDockerSendsNoDockerStart(t *testing.T) {
	vmm := &dockerGuestVMM{fakeVMM: &fakeVMM{}}
	m := newTestManager(&fakeInputRunner{}, vmm)
	if _, err := m.WakeSandbox(t.Context(), browserWake("sbx-plain")); err != nil {
		t.Fatalf("WakeSandbox: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), "sbx-plain") })
	if slices.Contains(vmm.seen(), sandboxproto.OpDockerStart) {
		t.Fatalf("ops %v; a session without docker got docker_start", vmm.seen())
	}
}

func TestDockerSessionRefusedEndsTheBoot(t *testing.T) {
	for _, tc := range []struct {
		name    string
		refusal *sandboxproto.GuestError
		detail  string
	}{
		{"no engine", &sandboxproto.GuestError{Code: sandboxproto.CodeUnsupported, Message: "this image has no Docker Engine"}, "this image has no Docker Engine"},
		{"old guest", &sandboxproto.GuestError{Code: sandboxproto.CodeInvalidRequest, Message: `unknown op "docker_start"`}, "cannot start Docker yet"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vmm := &dockerGuestVMM{fakeVMM: &fakeVMM{}, refusal: tc.refusal}
			m := newTestManager(&fakeInputRunner{}, vmm)
			req := browserWake("sbx-refused")
			req.Docker = true
			_, err := m.WakeSandbox(t.Context(), req)
			var de *SandboxDockerError
			if !errors.As(err, &de) || !strings.Contains(de.Detail, tc.detail) {
				t.Fatalf("err = %v; want a SandboxDockerError naming %q", err, tc.detail)
			}
			if slices.Contains(vmm.seen(), sandboxproto.OpTemplateStart) {
				t.Fatalf("ops %v; the browser started after Docker failed", vmm.seen())
			}
		})
	}
}
