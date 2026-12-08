// adr: 20261124075005 amendment 24 — a browser or desktop action that fails
// with nothing on standard output answers why from its standard error: the
// last line gregale-desktop or gregale-browser printed as its own, within
// the action's max_output_bytes, instead of only its exit code.

package vmmdgrpc_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
)

func TestActionOutput(t *testing.T) {
	stderr := []byte("gregale-desktop: no program named xyz\n")
	noisy := []byte("[1208/120000:ERROR:gpu_init.cc] GPU off\nDBus noise\ngregale-browser: navigation failed: net::ERR_NAME_NOT_RESOLVED\nlate noise\n")
	for _, tc := range []struct {
		name      string
		res       fcvm.SandboxTaskResult
		maxOutput int64
		want      string
		truncated bool
	}{
		{"a success keeps its output", fcvm.SandboxTaskResult{Output: []byte("ok\n"), Stderr: []byte("warning\n")}, 4096, "ok\n", false},
		{"a success keeps its truncation", fcvm.SandboxTaskResult{Output: []byte("ok"), Truncated: true}, 4096, "ok", true},
		{"a failure with output keeps it", fcvm.SandboxTaskResult{ExitCode: 1, Output: []byte("why\n"), Stderr: stderr}, 4096, "why\n", false},
		{"a failure without output answers stderr", fcvm.SandboxTaskResult{ExitCode: 2, Output: []byte(" \n"), Stderr: stderr}, 4096,
			"gregale-desktop: no program named xyz", false},
		{"the tool's own line wins over noise", fcvm.SandboxTaskResult{ExitCode: 1, Stderr: noisy}, 4096,
			"gregale-browser: navigation failed: net::ERR_NAME_NOT_RESOLVED", false},
		{"other stderr is kept whole", fcvm.SandboxTaskResult{ExitCode: 1, Stderr: []byte("Traceback\n  boom\n")}, 4096, "Traceback\n  boom", false},
		{"dropped stderr is truncated", fcvm.SandboxTaskResult{ExitCode: 1, Stderr: stderr, StderrCut: true}, 4096,
			"gregale-desktop: no program named xyz", true},
		{"within max_output_bytes", fcvm.SandboxTaskResult{ExitCode: 2, Stderr: []byte("gregale-desktop: é" + strings.Repeat("x", 40))}, 18,
			"gregale-desktop: ", true},
		{"a failure with neither stays empty", fcvm.SandboxTaskResult{ExitCode: 2}, 4096, "", false},
	} {
		got, truncated := vmmdgrpc.ActionOutput(tc.res, tc.maxOutput)
		if string(got) != tc.want || truncated != tc.truncated || !utf8.Valid(got) || int64(len(got)) > tc.maxOutput {
			t.Errorf("%s: %q truncated %v, want %q truncated %v", tc.name, got, truncated, tc.want, tc.truncated)
		}
	}
}
