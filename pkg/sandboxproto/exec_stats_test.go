package sandboxproto_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxExecStatsValidation(t *testing.T) {
	req := sandboxproto.Request{Op: sandboxproto.OpExecStats, Handle: "c0123456789abcdef"}
	if err := req.Validate(); err != nil {
		t.Fatal(err)
	}
	req.Live = true
	if err := req.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (sandboxproto.Request{Op: sandboxproto.OpExecList, Live: true}).Validate(); err == nil {
		t.Fatal("accepted live on exec_list")
	}
	for _, bad := range []string{"", "cmd", "../log"} {
		req.Handle = bad
		if req.Validate() == nil {
			t.Errorf("allowed invalid handle %q", bad)
		}
	}
}
