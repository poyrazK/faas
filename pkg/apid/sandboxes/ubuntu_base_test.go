package sandboxes_test

// adr: 20261128180407 amendment 2 — with the Ubuntu base on, preset ubuntu
// is a preset session (no image run), ahead of the image path, and takes no
// image, template, pull or browser.

import (
	"context"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestCreateUbuntuBase(t *testing.T) {
	f := newFixture(t)
	var ensured int
	f.h.EnsureImage = func(_ context.Context, _ state.Account, src api.SandboxImageSource) (string, string, *api.Problem) {
		ensured++
		return "11111111-1111-1111-1111-111111111111", src.Image, nil
	}
	f.h.UbuntuImage = "ghcr.io/onebox-faas/sandbox-ubuntu@sha256:" + "cd0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcd"
	f.h.UbuntuBase = true

	sb, code := f.create(t, pro(), `{"preset":"ubuntu"}`)
	if code != http.StatusCreated || sb.Preset != api.SandboxPresetUbuntu || sb.Image != "" || sb.RAMMB != api.SandboxImageDefaultRAMMB {
		t.Fatalf("create = %d %+v", code, sb)
	}
	if sb, code := f.create(t, pro(), `{"preset":"ubuntu","ram_mb":512}`); code != http.StatusCreated || sb.RAMMB != 512 {
		t.Fatalf("sized = %d %+v", code, sb)
	}
	var p api.Problem
	for _, body := range []string{
		`{"preset":"ubuntu","image":"ghcr.io/acme/box"}`,
		`{"preset":"ubuntu","template":"mine"}`,
		`{"preset":"ubuntu","pull":"always"}`,
		`{"preset":"ubuntu","browser":true,"ram_mb":1024}`,
	} {
		if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", &p); code != http.StatusBadRequest {
			t.Fatalf("%s = %d %+v", body, code, p)
		}
	}
	if ensured != 0 {
		t.Fatalf("the base path ran %d image runs", ensured)
	}

	// Off, the image path serves the preset as before.
	f.h.UbuntuBase = false
	if sb, code := f.create(t, pro(), `{"preset":"ubuntu"}`); code != http.StatusCreated || sb.Preset != api.SandboxPresetImage || ensured != 1 {
		t.Fatalf("image path = %d %+v (ensured %d)", code, sb, ensured)
	}
}
