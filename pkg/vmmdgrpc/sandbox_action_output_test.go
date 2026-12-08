// adr: 20261124075005 amendment 24 — a browser or desktop action that fails
// with nothing on standard output answers the start of its standard error,
// where gregale-desktop and gregale-browser print why, instead of only its
// exit code.

package vmmdgrpc_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
)

func TestActionOutput(t *testing.T) {
	stderr := []byte("gregale-desktop: no program named xyz\n")
	for _, tc := range []struct {
		name string
		res  fcvm.SandboxTaskResult
		want string
	}{
		{"a success keeps its output", fcvm.SandboxTaskResult{Output: []byte("ok\n"), Stderr: []byte("warning\n")}, "ok\n"},
		{"a failure with output keeps it", fcvm.SandboxTaskResult{ExitCode: 1, Output: []byte("why\n"), Stderr: stderr}, "why\n"},
		{"a failure without output answers stderr", fcvm.SandboxTaskResult{ExitCode: 2, Output: []byte(" \n"), Stderr: stderr}, string(stderr)},
		{"a failure with neither stays empty", fcvm.SandboxTaskResult{ExitCode: 2}, ""},
	} {
		if got := string(vmmdgrpc.ActionOutput(tc.res)); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
