package sandboxproto_test

import (
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxExecOutputWaitValidation(t *testing.T) {
	for _, tc := range []struct {
		mode string
		ms   int64
		ok   bool
	}{
		{"", 0, true}, {"output", 1, true}, {"exit", 45000, true},
		{"", 1, false}, {"output", 0, false}, {"exit", -1, false}, {"exit", 45001, false}, {"other", 1, false},
	} {
		req := sandboxproto.Request{Op: sandboxproto.OpExecOutput, Handle: "c0123456789abcdef", WaitFor: tc.mode, WaitMillis: tc.ms}
		err := req.Validate()
		if (err == nil) != tc.ok || (!tc.ok && !errors.Is(err, sandboxproto.ErrInvalidRequest)) {
			t.Errorf("wait %q %d: %v", tc.mode, tc.ms, err)
		}
		if tc.mode != "" || tc.ms != 0 {
			req.Op = sandboxproto.OpExecList
			if !errors.Is(req.Validate(), sandboxproto.ErrInvalidRequest) {
				t.Errorf("allowed wait on %s", req.Op)
			}
		}
	}
}
