package main_test

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

// The build log streams to stdout and packing/upload/recovery hints to
// stderr; a test run shows neither unless the deploy fails.
func TestTestDeployCaptureHidesBothStreams(t *testing.T) {
	cases := []struct {
		name      string
		ok        bool
		wantOut   []string
		wantErr   []string
		absentAll []string
	}{
		{"success", true, []string{"deploying api…", "deployed api"}, []string{"Secret detected in .env:1"}, []string{"build step", "packing 2 file(s)", "Recovery: gregale release resume"}},
		{"failure", false, []string{"deploying api…"}, []string{"deploy of api failed", "build step: npm install", "packing 2 file(s)", "build failed: exit 1"}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, stdout, stderr bytes.Buffer
			previousOut, previousErr := *main.OsStdout, *main.OsStderr
			*main.OsStdout, *main.OsStderr = &stdout, &stderr
			t.Cleanup(func() { *main.OsStdout, *main.OsStderr = previousOut, previousErr })

			finish := main.BeginTestDeployCapture(&out, "api")
			_, _ = fmt.Fprintln(*main.OsStderr, "packing 2 file(s) from app")
			_, _ = fmt.Fprintln(*main.OsStderr, "Recovery: gregale release resume abc")
			_, _ = fmt.Fprintln(*main.OsStderr, "Secret detected in .env:1 (API_KEY → stripe, high)")
			_, _ = fmt.Fprintln(*main.OsStdout, "build step: npm install")
			if !tc.ok {
				_, _ = fmt.Fprintln(*main.OsStderr, "build failed: exit 1")
			}
			finish(tc.ok)

			if *main.OsStdout != &stdout || *main.OsStderr != &stderr {
				t.Fatal("capture did not restore stdout and stderr")
			}
			all := out.String() + stdout.String() + stderr.String()
			for _, want := range tc.wantOut {
				if !strings.Contains(out.String(), want) {
					t.Errorf("progress output %q lacks %q", out.String(), want)
				}
			}
			for _, want := range tc.wantErr {
				if !strings.Contains(stderr.String(), want) {
					t.Errorf("stderr %q lacks %q", stderr.String(), want)
				}
			}
			for _, absent := range tc.absentAll {
				if strings.Contains(all, absent) {
					t.Errorf("captured line %q leaked: %q", absent, all)
				}
			}
		})
	}
}
