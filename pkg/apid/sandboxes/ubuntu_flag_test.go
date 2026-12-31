package sandboxes_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// ADR-20261128180407 amendment 8: with its image or base on, preset ubuntu
// still needs the account's sandbox-ubuntu flag, so it can be tried on one
// account first. Other presets and hosted repair do not.
func TestUbuntuNeedsTheAccountsFlag(t *testing.T) {
	for name, base := range map[string]bool{"image": false, "base": true} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.h.UbuntuBase = base
			f.h.UbuntuImage = "ghcr.io/onebox-faas/sandbox-ubuntu@sha256:" + "cd0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcd"
			ensured := 0
			f.h.EnsureImage = func(_ context.Context, _ state.Account, src api.SandboxImageSource) (string, string, *api.Problem) {
				ensured++
				return "11111111-1111-1111-1111-111111111111", src.Image, nil
			}
			on := false
			f.h.CapabilityOn = func(r *http.Request, _ state.Account, capability string) bool {
				if capability != "sandbox-ubuntu" {
					return true
				}
				if r == nil {
					t.Error("the flag was decided without the request, which names the organization")
				}
				return on
			}
			const body = `{"preset":"ubuntu"}`
			var p api.Problem
			if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", &p); code != http.StatusUnprocessableEntity ||
				p.Code != api.CodeSandboxUnsupported || ensured != 0 {
				t.Fatalf("with the flag off = %d %+v, %d images ensured", code, p, ensured)
			}
			if _, code := f.create(t, pro(), `{"preset":"codex"}`); code != http.StatusCreated {
				t.Fatalf("another preset with the flag off = %d", code)
			}
			f.h.Repair = true
			if _, err := f.h.AdmitRepair(t.Context(), pro()); err != nil {
				t.Fatalf("a repair with the flag off: %v", err)
			}
			on = true
			if _, code := f.create(t, pro(), body); code != http.StatusCreated {
				t.Fatalf("with the flag on = %d", code)
			}
		})
	}
}

// An agent's gregale_sandbox opens preset ubuntu under the same switches and
// flag as POST /v1/sandboxes, for a thread's call and for a run's.
func TestUbuntuExecSessionNeedsTheAccountsFlag(t *testing.T) {
	const image = "ghcr.io/onebox-faas/sandbox-ubuntu@sha256:" + "cd0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcd"
	for name, tc := range map[string]struct {
		base      bool
		image     string
		flag      bool
		admitted  bool
		wantImage string
	}{
		"base, flag off":  {base: true},
		"image, flag off": {image: image},
		"nothing set up":  {flag: true},
		"base, flag on":   {base: true, flag: true, admitted: true},
		"image, flag on":  {image: image, flag: true, admitted: true, wantImage: image},
	} {
		for _, run := range []bool{false, true} {
			t.Run(name+map[bool]string{false: ", thread", true: ", run"}[run], func(t *testing.T) {
				f := newFixture(t)
				f.h.UbuntuBase, f.h.UbuntuImage = tc.base, tc.image
				f.h.EnsureImage = func(_ context.Context, _ state.Account, src api.SandboxImageSource) (string, string, *api.Problem) {
					return "11111111-1111-1111-1111-111111111111", src.Image, nil
				}
				f.h.CapabilityOn = func(_ *http.Request, _ state.Account, capability string) bool {
					return capability != "sandbox-ubuntu" || tc.flag
				}
				open := func(preset string) *api.Problem {
					o := agentstore.ExecOpen{Preset: preset}
					if run {
						_, _, p := f.h.AdmitRunExecSession(t.Context(), pro(), o, runCall("run-1", "call-"+preset))
						return p
					}
					_, _, p := f.h.AdmitExecSession(t.Context(), pro(), o,
						agentstore.SandboxTaskCall{EndpointID: "ep-1", ThreadID: "t-1", ToolCallID: "call-" + preset, IssuedAt: f.now})
					return p
				}
				p := open("ubuntu")
				if !tc.admitted {
					if p == nil || p.Code != api.CodeSandboxUnsupported || len(f.store.sessions) != 0 {
						t.Fatalf("problem = %+v, %d sessions; want sandbox_unsupported and none", p, len(f.store.sessions))
					}
					if p := open("codex"); p != nil {
						t.Fatalf("another preset: %+v", p)
					}
					return
				}
				if p != nil || len(f.store.sessions) != 1 || f.store.admitted.ImageRef != tc.wantImage {
					t.Fatalf("problem = %+v, %d sessions, image %q; want one with image %q", p, len(f.store.sessions), f.store.admitted.ImageRef, tc.wantImage)
				}
			})
		}
	}
}
