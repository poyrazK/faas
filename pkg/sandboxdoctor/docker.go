package sandboxdoctor

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/onebox-faas/faas/pkg/api"
)

// dockerLogPath is where guest init writes dockerd's output
// (ADR-20261207161113 §3).
const dockerLogPath = "/var/log/gregale/dockerd.log"

const (
	dockerLogTailLines   = 20
	dockerLogLineMaxRune = 300
	dockerVersionMaxRune = 64
)

// checkDocker prints the daemon's version (empty when it does not answer),
// then the end of its log. The arguments are fixed; nothing comes from the
// caller. timeout keeps a hung daemon from holding the exec when the image
// has coreutils.
const checkDocker = `
t=""
if command -v timeout >/dev/null 2>&1; then t="timeout 5"; fi
v=$($t docker version --format '{{.Server.Version}}' 2>/dev/null | head -n 1)
printf '%s\n' "$v"
tail -n "$2" "$1" 2>/dev/null
`

// Docker is the session's Docker Engine (ADR-20261207161113 §11), present
// only for a session created with docker: true.
type Docker struct {
	Status  string   `json:"status"`
	Version string   `json:"version,omitempty"`
	LogTail []string `json:"log_tail,omitempty"`
	Summary string   `json:"summary"`
	Next    string   `json:"next,omitempty"`
}

func inspectDocker(ctx context.Context, client *api.Client, sb api.Sandbox, session Session) Docker {
	if session.Availability != "ready" || sb.Token == "" {
		d := Docker{Status: "not_tested", Summary: "The sandbox has no ready guest to check Docker in.", Next: session.Next}
		if session.Outcome != nil && session.Outcome.Code == api.CodeSandboxDockerUnavailable {
			d.Status, d.Summary = "unavailable", "Docker did not start: "+session.Outcome.Message
			d.Next = "Use an agent or Ubuntu session, or build the image FROM a Gregale base so it has dockerd."
		}
		return d
	}
	checkCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req := struct {
		Command        []string `json:"cmd"`
		TimeoutMillis  int      `json:"timeout_ms"`
		MaxOutputBytes int      `json:"max_output_bytes"`
	}{[]string{"/bin/sh", "-c", checkDocker, "gregale-sandbox-doctor", dockerLogPath, strconv.Itoa(dockerLogTailLines)}, 8000, 16384}
	raw, err := client.SandboxData(checkCtx, sb.ID, sb.Token, http.MethodPost, "/exec", nil, req)
	if err != nil {
		return Docker{Status: "not_tested", Summary: "The sandbox command API did not return a Docker check.",
			Next: "Check that the session is still ready, then run doctor again."}
	}
	return interpretDockerResult(raw)
}

func interpretDockerResult(raw json.RawMessage) Docker {
	d := Docker{Status: "not_tested", Summary: "The guest did not return a usable Docker check.",
		Next: "Run doctor again; if it repeats, check the session with exec."}
	var exec api.SandboxForegroundExecResult
	if err := json.Unmarshal(raw, &exec); err != nil {
		return d
	}
	if exec.TimedOut {
		d.Status, d.Summary = "stopped", "Docker did not answer within the check's time."
		d.Next = "dockerd may be hung or starting; see the log below or restart the session."
		return d
	}
	if exec.ExitCode != 0 {
		return d
	}
	lines := strings.Split(strings.TrimRight(exec.Stdout, "\n"), "\n")
	version := cleanGuestLine(lines[0], dockerVersionMaxRune)
	d.LogTail = cleanLogTail(lines[1:])
	if version == "" {
		d.Status, d.Summary = "stopped", "Docker Engine is not answering on /var/run/docker.sock."
		d.Next = "Guest init restarts dockerd at most 5 times in 5 minutes; after that it stays down until the session restarts. The log below ends with why."
		return d
	}
	d.Status, d.Version = "running", version
	d.Summary, d.Next = "Docker Engine "+version+" is running.", ""
	return d
}

func cleanLogTail(lines []string) []string {
	if len(lines) > dockerLogTailLines {
		lines = lines[len(lines)-dockerLogTailLines:]
	}
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if line = cleanGuestLine(line, dockerLogLineMaxRune); line != "" {
			out = append(out, line)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// cleanGuestLine drops control characters, so a guest's log cannot move the
// terminal's cursor or colour the doctor's output, and caps the line.
func cleanGuestLine(line string, max int) string {
	var b strings.Builder
	n := 0
	for _, r := range line {
		if n == max {
			b.WriteString("…")
			break
		}
		if r == '\t' {
			r = ' '
		}
		if unicode.IsControl(r) || r == unicode.ReplacementChar {
			continue
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}
