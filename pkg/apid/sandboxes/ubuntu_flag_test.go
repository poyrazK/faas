package sandboxes_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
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
