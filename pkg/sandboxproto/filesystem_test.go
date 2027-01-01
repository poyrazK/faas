package sandboxproto_test

import (
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// adr: 20270101094500 — a files operation reaches outside the workspace only
// by absolute paths, as the session's user or root, and a code run alone
// carries its own environment.
func TestFilesystemRequestValidation(t *testing.T) {
	for name, tc := range map[string]struct {
		req sandboxproto.Request
		ok  bool
	}{
		"read":                  {sandboxproto.Request{Op: sandboxproto.OpFileRead, Path: "/etc/hosts"}, true},
		"list as root":          {sandboxproto.Request{Op: sandboxproto.OpFileList, Path: "/root", RunAs: sandboxproto.RunAsRoot}, true},
		"rename":                {sandboxproto.Request{Op: sandboxproto.OpFileRename, Path: "/tmp/a", To: "/workspace/a"}, true},
		"a relative path":       {sandboxproto.Request{Op: sandboxproto.OpFileRead, Path: "a"}, false},
		"a relative new name":   {sandboxproto.Request{Op: sandboxproto.OpFileRename, Path: "/tmp/a", To: "a"}, false},
		"another user":          {sandboxproto.Request{Op: sandboxproto.OpFileRead, Path: "/etc/hosts", RunAs: "nobody"}, false},
		"a command":             {sandboxproto.Request{Op: sandboxproto.OpExecList}, false},
		"a watch":               {sandboxproto.Request{Op: sandboxproto.OpFileWatch, Path: "/etc", TimeoutMillis: 1000}, false},
		"an operation's prefix": {sandboxproto.Request{Op: sandboxproto.OpFileRange, Path: "/etc/hosts", MaxBytes: 1}, false},
	} {
		tc.req.Filesystem = true
		if err := tc.req.Validate(); (err == nil) != tc.ok || (!tc.ok && !errors.Is(err, sandboxproto.ErrInvalidRequest)) {
			t.Errorf("%s: %v, want accepted %v", name, err, tc.ok)
		}
	}
}

func TestCodeEnvValidation(t *testing.T) {
	run := sandboxproto.Request{Op: sandboxproto.OpCodeRun, Code: "1", TimeoutMillis: 1000, MaxOutputBytes: 1 << 10, CodeEnv: map[string]string{"A": "1"}}
	if err := run.Validate(); err != nil {
		t.Fatal(err)
	}
	run.CodeEnv = map[string]string{"A=B": "1"}
	if run.Validate() == nil {
		t.Error("accepted a variable name with =")
	}
	if (sandboxproto.Request{Op: sandboxproto.OpExecList, CodeEnv: map[string]string{"A": "1"}}).Validate() == nil {
		t.Error("accepted code_env on exec_list")
	}
}
