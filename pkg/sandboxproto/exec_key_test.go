package sandboxproto_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxCommandKeyContract(t *testing.T) {
	req := sandboxproto.Request{Op: sandboxproto.OpExec, Argv: []string{"true"}, TimeoutMillis: 1000, MaxOutputBytes: 100, Background: true}
	for _, key := range []string{"", strings.Repeat("f", 64)} {
		req.CommandKey = key
		if err := req.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{"raw", strings.Repeat("a", 63), strings.Repeat("G", 64), strings.Repeat("0", 65)} {
		req.CommandKey = key
		if !errors.Is(req.Validate(), sandboxproto.ErrInvalidRequest) {
			t.Errorf("accepted %q", key)
		}
	}
	req.CommandKey = strings.Repeat("a", 64)
	req.Background = false
	if req.Validate() == nil {
		t.Fatal("foreground accepted command key")
	}
	if (sandboxproto.Request{Op: sandboxproto.OpExecList, CommandKey: req.CommandKey, Background: true}).Validate() == nil {
		t.Fatal("list accepted command key")
	}
	p := sandboxproto.Problem(sandboxproto.ErrorFrame{Code: sandboxproto.CodeCommandConflict})
	if p.Status != http.StatusConflict || p.Code != api.CodeSandboxCommandConflict {
		t.Fatalf("conflict: %v", p)
	}
}
