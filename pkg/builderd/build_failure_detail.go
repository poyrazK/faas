package builderd

// build_failure_detail.go — what a failed build's own output says went wrong.
//
// A failed source build used to reach the customer as "build exited 1" with
// the generic build_failed hint and no relevant logs: the failing step and
// its output were only in the build log, which a GitHub-push deploy never
// prints. readBuildFailure lifts them out of the guest's log tail so the
// deployment row, the failure email, `gregale inspect --errors` and the
// dashboard all say which step failed and what it printed.

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	// buildFailureMaxLines caps the failing step's output kept as relevant
	// logs; buildctl's own failed-step summary keeps about ten.
	buildFailureMaxLines = 12
	// buildFailureStepRunes caps the step name in the error message: a
	// Dockerfile RUN step is the whole command.
	buildFailureStepRunes = 80
	// buildFailureLineBytes is the per-entry cap relevant logs assume.
	buildFailureLineBytes = 512
)

var (
	ansiEscape = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)
	// buildkitStep is a plain-progress line: "#13 install mise packages: rust",
	// "#13 0.151 mise ERROR …", "#13 ERROR: process …".
	buildkitStep = regexp.MustCompile(`^#(\d+) (.*)$`)
	// buildkitElapsed is the elapsed-seconds prefix of a step's output line.
	buildkitElapsed = regexp.MustCompile(`^\d+\.\d+(?: |$)`)
	// missingBuildSecret is a RUN step reading a secret mount the build was
	// not given: BuildKit mounts nothing for an undeclared id, and refuses a
	// required one.
	missingBuildSecret = regexp.MustCompile(`/run/secrets/([A-Za-z0-9._-]+): [Nn]o such file or directory|secret ([A-Za-z0-9._-]+): not found`)
	// miseUnknownTool is mise refusing a short tool name its registry lacks.
	miseUnknownTool = regexp.MustCompile(`mise ERROR (\S+) not found in mise tool registry`)
)

// buildFailureDetail is the failing step, its output and, for a cause the
// output proves, guidance that replaces the generic build_failed copy.
type buildFailureDetail struct {
	Step  string   // BuildKit's name for the failed step; empty when none was found
	Line  string   // the output line most likely to say why
	Lines []string // the step's last output lines, oldest first
	Hint  string
	Fix   string
	// Why replaces the catalog's why when the cause is known before any
	// build step ran; empty keeps it.
	Why string
}

// readBuildFailure reads the customer's [build] section of a failed build's
// log tail. buildkitd's daemon log after it repeats generic exec errors for
// every failure, so it is never read.
func readBuildFailure(logTail string) buildFailureDetail {
	build, _, _ := strings.Cut(logTail, "\n[buildkitd]\n")
	lines := strings.Split(ansiEscape.ReplaceAllString(build, ""), "\n")
	step, output, found := buildkitFailedStep(lines)
	if !found {
		output = lastBuildOutput(lines)
	}
	output = tidyBuildOutput(output)
	detail := buildFailureDetail{Step: step, Lines: output, Line: tellingBuildLine(output)}
	reason := buildkitFailureReason(lines)
	if detail.Line == "" {
		// BuildKit refused the step before it printed anything, such as a
		// required secret mount it was not given.
		detail.Line = reason
	}
	detail.Hint, detail.Fix = knownBuildCause(append(append([]string(nil), output...), reason))
	return detail
}

// buildkitFailureReason is BuildKit's own reason for the failure: buildctl's
// closing "error: failed to solve:" line, else the last "#N ERROR:" line.
func buildkitFailureReason(lines []string) string {
	for i := len(lines) - 1; i >= 0; i-- {
		if reason, ok := strings.CutPrefix(strings.TrimSpace(lines[i]), "error: failed to solve: "); ok {
			return truncateUTF8(reason, buildFailureLineBytes)
		}
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if m := buildkitStep.FindStringSubmatch(lines[i]); m != nil {
			if reason, ok := strings.CutPrefix(m[2], "ERROR: "); ok {
				return truncateUTF8(reason, buildFailureLineBytes)
			}
		}
	}
	return ""
}

// buildkitFailedStep returns the failed step and its output. It prefers the
// summary buildctl prints after a failure ("------ / > step: / output /
// ------"), then the step whose progress shows "#N ERROR:".
func buildkitFailedStep(lines []string) (string, []string, bool) {
	for i := len(lines) - 2; i >= 0; i-- {
		header := lines[i+1]
		if strings.TrimSpace(lines[i]) != "------" || !strings.HasPrefix(header, " > ") || !strings.HasSuffix(header, ":") {
			continue
		}
		var output []string
		for _, line := range lines[i+2:] {
			if strings.TrimSpace(line) == "------" {
				break
			}
			output = append(output, buildkitElapsed.ReplaceAllString(line, ""))
		}
		return strings.TrimSuffix(strings.TrimPrefix(header, " > "), ":"), output, true
	}
	failed := ""
	for i := len(lines) - 1; i >= 0 && failed == ""; i-- {
		if m := buildkitStep.FindStringSubmatch(lines[i]); m != nil && strings.HasPrefix(m[2], "ERROR: ") {
			failed = m[1]
		}
	}
	if failed == "" {
		return "", nil, false
	}
	step := ""
	var output []string
	for _, line := range lines {
		m := buildkitStep.FindStringSubmatch(line)
		if m == nil || m[1] != failed {
			continue
		}
		switch text := m[2]; {
		case buildkitElapsed.MatchString(text):
			output = append(output, buildkitElapsed.ReplaceAllString(text, ""))
		case step == "" && !strings.HasPrefix(text, "ERROR: ") && text != "..." && !strings.HasPrefix(text, "DONE "):
			step = text
		}
	}
	return step, output, true
}

// lastBuildOutput is the end of a build that failed outside BuildKit, such as
// Railpack's plan step or the build script itself.
func lastBuildOutput(lines []string) []string {
	var kept []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "[build]") || strings.HasPrefix(trimmed, "[guest build output]") ||
			strings.HasPrefix(trimmed, "FAILED:") || strings.HasPrefix(trimmed, "time=\"") || strings.HasPrefix(trimmed, "+ ") {
			continue
		}
		kept = append(kept, line)
	}
	return kept[max(0, len(kept)-8):]
}

// tidyBuildOutput drops blank and repeated lines and keeps the last
// buildFailureMaxLines, each cut to buildFailureLineBytes.
func tidyBuildOutput(lines []string) []string {
	var out []string
	for _, line := range lines {
		line = strings.TrimRight(line, " \t\r")
		if strings.TrimSpace(line) == "" || (len(out) > 0 && out[len(out)-1] == line) {
			continue
		}
		out = append(out, truncateUTF8(line, buildFailureLineBytes))
	}
	return out[max(0, len(out)-buildFailureMaxLines):]
}

// tellingBuildLine picks the first error line, then the first line naming a
// failure, then the last line.
func tellingBuildLine(lines []string) string {
	for _, markers := range [][]string{
		{"error", "fatal"},
		{"failed", "not found", "no such file", "permission denied", "cannot ", "can't "},
	} {
		for _, line := range lines {
			lower := strings.ToLower(line)
			for _, marker := range markers {
				if strings.Contains(lower, marker) {
					return strings.TrimSpace(line)
				}
			}
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.TrimSpace(lines[len(lines)-1])
}

// knownBuildCause returns the hint and fix for a cause the output proves.
func knownBuildCause(lines []string) (hint, fix string) {
	text := strings.Join(lines, "\n")
	if m := missingBuildSecret.FindStringSubmatch(text); m != nil {
		id := m[1] + m[2]
		return fmt.Sprintf("the build reads secret `%s`, but this deploy passes no build secret with that id", id),
			fmt.Sprintf("• map it to an app secret in gregale.yaml:\n  build:\n    secrets:\n      - id: %s\n        secret: MY_SECRET\n"+
				"• set that app secret: `gregale env set --app <slug> MY_SECRET=… --build-only`\n"+
				"• deploy again; see https://gregale.dev/docs/deploys#dockerfile-builds", id)
	}
	if m := miseUnknownTool.FindStringSubmatch(text); m != nil {
		tool := m[1]
		fix = "• use the full name mise suggests under \"Did you mean?\" (such as `aqua:<owner>/<repo>`) in mise.toml, or remove the tool"
		for _, line := range lines {
			if s := strings.TrimSpace(line); strings.Contains(s, ":") && strings.HasSuffix(s, "/"+tool) && !strings.Contains(s, " ") {
				fix = fmt.Sprintf("• write `%s` instead of `%s` in mise.toml, or remove the tool", s, tool)
				break
			}
		}
		return fmt.Sprintf("mise has no tool named `%s` in its registry", tool), fix + "\n• deploy again"
	}
	return "", ""
}

// message is the error-message suffix: the failed step and why.
func (d buildFailureDetail) message() string {
	step := strings.Join(strings.Fields(d.Step), " ")
	if utf8.RuneCountInString(step) > buildFailureStepRunes {
		step = string([]rune(step)[:buildFailureStepRunes-1]) + "…"
	}
	switch {
	case step != "" && d.Line != "":
		return `step "` + step + `" failed: ` + d.Line
	case step != "":
		return `step "` + step + `" failed`
	default:
		return d.Line
	}
}

// relevantLogs is the step's output as deployment relevant logs, the telling
// line at level error.
func (d buildFailureDetail) relevantLogs(at time.Time) []api.LogExcerpt {
	if len(d.Lines) == 0 {
		return nil
	}
	ts := at.UTC().Format(time.RFC3339)
	logs := make([]api.LogExcerpt, 0, len(d.Lines))
	for _, line := range d.Lines {
		level := "info"
		if strings.TrimSpace(line) == d.Line {
			level = "error"
		}
		logs = append(logs, api.LogExcerpt{Timestamp: ts, Level: level, Source: "build", Message: line})
	}
	return logs
}

func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
