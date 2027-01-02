package api

import (
	"fmt"
	"strings"
)

// SandboxCommandEnd is what a sandbox command's hint is read from.
type SandboxCommandEnd struct {
	SandboxCommandTermination
	ExitCode int
	TimedOut bool
	Stdout   string
	Stderr   string
}

// sandboxHintScanBytes bounds how much of a stream's end is searched: tools
// print the cause of a failure last.
const sandboxHintScanBytes = 16 << 10

// Messages of the common tools for a name that does not resolve or a
// connection that is refused or never answers, which is how a sandbox's
// network mode shows to a command.
var sandboxNetworkFailures = []string{
	"Could not resolve host", "Temporary failure in name resolution", "Name or service not known",
	"bad address", "getaddrinfo ENOTFOUND", "getaddrinfo EAI_AGAIN", "ETIMEDOUT", "Network is unreachable",
	"Connection timed out", "no such host",
}

// SandboxCommandHint returns the next step for a command that failed on a
// limit of its sandbox, or "" when the failure is the command's own. It
// repeats none of the output: a hint is platform text, and the output is
// untrusted data.
func SandboxCommandHint(c SandboxCommandEnd) string {
	d := c.Diagnostics
	if c.TerminationReason == "oom_killed" || c.ExitCode != 0 && d != nil && d.OOMKills != nil && *d.OOMKills > 0 {
		peak := ""
		if d != nil && d.PeakMemoryMB != nil {
			peak = fmt.Sprintf(" at a peak of %d MB", *d.PeakMemoryMB)
		}
		return "The command ran out of memory" + peak + ". Retrying it unchanged will fail again: run fewer jobs in parallel, or start a sandbox with more RAM (ram_mb)."
	}
	if c.ExitCode != 0 && d != nil && d.PIDsLimitHits != nil && *d.PIDsLimitHits > 0 {
		return "The command reached its process limit. Run fewer processes at once, or raise limits for this command."
	}
	if c.TimedOut {
		return "The command reached its timeout and was stopped. Run long work in the background, or give it a longer timeout."
	}
	if c.ExitCode == 0 {
		return ""
	}
	output := tailBytes(c.Stderr, sandboxHintScanBytes) + "\n" + tailBytes(c.Stdout, sandboxHintScanBytes)
	if strings.Contains(output, "No space left on device") || strings.Contains(output, "ENOSPC") {
		return "The disk is full. Remove build output or caches (du -xh -d1 / | sort -h), or start a sandbox with a larger disk."
	}
	for _, m := range sandboxNetworkFailures {
		if strings.Contains(output, m) {
			return "A host could not be reached. The sandbox's network mode may block it: registries reaches package registries and Git hosts only, and none reaches nothing. Check the recent denials before you retry."
		}
	}
	return ""
}

func tailBytes(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}
