package sandboxproto_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestFileEditProtocol(t *testing.T) {
	old, replacement, empty := "alpha", "β", ""
	valid := api.SandboxFileEditRequest{Path: "main.go", OldText: old, NewText: &replacement}
	for _, edit := range []api.SandboxFileEditRequest{
		valid, {Path: "a", OldText: old, NewText: &empty, DryRun: true, ExpectedMatches: 1000, ExpectedSHA256: strings.Repeat("aF", 32)},
	} {
		if err := (sandboxproto.Request{Op: sandboxproto.OpFileEdit, Edit: &edit}).Validate(); err != nil {
			t.Fatal(err)
		}
	}
	for _, req := range []sandboxproto.Request{
		{Op: sandboxproto.OpFileEdit},
		{Op: sandboxproto.OpFileEdit, Edit: &valid, Path: "other"},
		{Op: sandboxproto.OpFileWrite, Edit: &valid, Path: "other"},
	} {
		if !errors.Is(req.Validate(), sandboxproto.ErrInvalidRequest) {
			t.Fatalf("accepted %v", req)
		}
	}
	long := strings.Repeat("a", api.SandboxFileEditMaxTextBytes+1)
	for name, mutate := range map[string]func(*api.SandboxFileEditRequest){
		"no path":           func(e *api.SandboxFileEditRequest) { e.Path = "" },
		"empty match":       func(e *api.SandboxFileEditRequest) { e.OldText = "" },
		"implicit deletion": func(e *api.SandboxFileEditRequest) { e.NewText = nil },
		"no change":         func(e *api.SandboxFileEditRequest) { e.NewText = &old },
		"bad hash":          func(e *api.SandboxFileEditRequest) { e.ExpectedSHA256 = strings.Repeat("g", 64) },
		"negative count":    func(e *api.SandboxFileEditRequest) { e.ExpectedMatches = -1 },
		"over limit":        func(e *api.SandboxFileEditRequest) { e.ExpectedMatches = 1001 },
		"binary":            func(e *api.SandboxFileEditRequest) { e.OldText = "hello\x00" },
		"too long":          func(e *api.SandboxFileEditRequest) { e.NewText = &long },
	} {
		edit := valid
		mutate(&edit)
		req := sandboxproto.Request{Op: sandboxproto.OpFileEdit, Edit: &edit}
		if !errors.Is(req.Validate(), sandboxproto.ErrInvalidRequest) {
			t.Errorf("accepted %s", name)
		}
	}
}
