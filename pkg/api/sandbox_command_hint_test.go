package api

import (
	"strings"
	"testing"
)

func TestSandboxCommandHint(t *testing.T) {
	one, peak, zero := uint64(1), uint64(1003), uint64(0)
	oom := SandboxCommandTermination{TerminationReason: "oom_killed", Diagnostics: &SandboxCommandDiagnostics{OOMKills: &one, PeakMemoryMB: &peak}}
	// A build tool whose worker was killed exits by itself with a plain code.
	child := SandboxCommandTermination{TerminationReason: "exited", Diagnostics: &SandboxCommandDiagnostics{OOMKills: &one}}
	calm := SandboxCommandTermination{TerminationReason: "exited", Diagnostics: &SandboxCommandDiagnostics{OOMKills: &zero, PIDsLimitHits: &zero}}
	for name, tc := range map[string]struct {
		in   SandboxCommandEnd
		want string
	}{
		"oom":               {SandboxCommandEnd{SandboxCommandTermination: oom, ExitCode: 137}, "peak of 1003 MB"},
		"killed child":      {SandboxCommandEnd{SandboxCommandTermination: child, ExitCode: 1}, "out of memory."},
		"child, still fine": {SandboxCommandEnd{SandboxCommandTermination: child}, ""},
		"processes":         {SandboxCommandEnd{SandboxCommandTermination: SandboxCommandTermination{Diagnostics: &SandboxCommandDiagnostics{PIDsLimitHits: &one}}, ExitCode: 1}, "process limit"},
		"timeout":           {SandboxCommandEnd{TimedOut: true, ExitCode: 143}, "background"},
		"disk":              {SandboxCommandEnd{ExitCode: 1, Stderr: "tar: write error: No space left on device"}, "disk is full"},
		"network":           {SandboxCommandEnd{ExitCode: 6, Stderr: "curl: (6) Could not resolve host: example.com"}, "network mode"},
		"network on stdout": {SandboxCommandEnd{ExitCode: 1, Stdout: "npm error getaddrinfo ENOTFOUND example.com"}, "network mode"},
		"own failure":       {SandboxCommandEnd{SandboxCommandTermination: calm, ExitCode: 1, Stderr: "FAIL: TestX"}, ""},
		"success":           {SandboxCommandEnd{Stdout: "No space left on device"}, ""},
		"far from the end":  {SandboxCommandEnd{ExitCode: 1, Stderr: "ENOSPC" + strings.Repeat("x", sandboxHintScanBytes)}, ""},
	} {
		got := SandboxCommandHint(tc.in)
		if tc.want == "" && got != "" || !strings.Contains(got, tc.want) {
			t.Errorf("%s: hint %q, want %q", name, got, tc.want)
		}
		if strings.Contains(got, "example.com") {
			t.Errorf("%s: the hint repeats output: %q", name, got)
		}
	}
}
