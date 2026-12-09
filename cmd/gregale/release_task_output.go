package main

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

// releaseTaskFailure matches imaged's release-command failure detail.
var releaseTaskFailure = regexp.MustCompile(`release task ([0-9a-fA-F-]{36}) ended with status`)

// releaseTaskReceiptApp matches the app slug imaged names in the receipt path
// of that detail ("GET /v1/apps/<slug>/tasks/<id>").
var releaseTaskReceiptApp = regexp.MustCompile(`/v1/apps/([a-z0-9][a-z0-9-]*)/tasks/[0-9a-fA-F-]{36}`)

// urlPassword matches the password in a URL's userinfo, such as a database
// connection string a release command printed, which the CLI never knew. The
// password runs to the last '@' before the path, so an unescaped '@' in it is
// covered; an unescaped '/' cannot be told apart from the path (a valid URL
// escapes it), and stopping there keeps `host:port/path?u=a@b` intact.
var urlPassword = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://[^\s:/@]*:)[^\s/]*@`)

// secretAssignment matches a secret-named key and its value, as in a keyword
// DSN (`password=...`) or an environment dump (`PGPASSWORD=...`,
// `DATABASE_PASSWORD: ...`). Group 1 keeps the key and separator.
var secretAssignment = regexp.MustCompile(`(?i)(\b[A-Z0-9_.-]*(?:password|passwd|pwd|secret|token|api[_-]?key)[A-Z0-9_.-]*\s*[=:]\s*)("[^"]*"|'[^']*'|\S+)`)

// redactURLPasswords replaces every URL userinfo password in text with
// [redacted], keeping the scheme, user and host that make an error readable.
func redactURLPasswords(text string) string {
	return urlPassword.ReplaceAllString(text, "${1}[redacted]@")
}

// redactCommandOutput hides credentials in a line a customer command printed
// that the CLI shows unasked (release and seed output), so it can land in CI
// logs: URL passwords and the values of secret-named keys.
func redactCommandOutput(line string) string {
	return secretAssignment.ReplaceAllString(redactURLPasswords(line), "${1}[redacted]")
}

// commandOutputLines splits a captured output tail into lines. When the
// server dropped earlier output, the first line may start inside a
// connection string, where no pattern can recognise the password, so it is
// left out.
func commandOutputLines(text string, truncated bool) []string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if truncated && len(lines) > 0 {
		lines = lines[1:]
	}
	return lines
}

type appTaskReader interface {
	GetAppTask(ctx context.Context, slug, id string) (api.AppTaskResponse, error)
}

// printReleaseTaskOutput shows the captured output of a failed release
// command. The deployment error deliberately leaves it out (it reaches
// notifications), and the CLI had no command that read the task receipt, so
// a failed migration on prod 2026-11-19 showed only "exit code 4" and a raw
// API path.
func printReleaseTaskOutput(ctx context.Context, c appTaskReader, w io.Writer, slug string, d api.DeploymentResponse) {
	if c == nil {
		return
	}
	match := releaseTaskFailure.FindStringSubmatch(d.Error)
	if match == nil {
		return
	}
	if slug == "" {
		// `gregale deploys status <id>` knows only the deployment.
		// imaged names the app ID when it could not read the slug.
		if app := releaseTaskReceiptApp.FindStringSubmatch(d.Error); app != nil && uuid.Validate(app[1]) != nil {
			slug = app[1]
		}
	}
	if slug == "" {
		return
	}
	readCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	task, err := c.GetAppTask(readCtx, slug, match[1])
	if err != nil {
		// Saying nothing left the exit code as the only clue when the
		// receipt route answered 501 (MCP Tasks prod probe 2026-11-22).
		_, _ = fmt.Fprintf(w, "  output from your release command is unavailable: %s\n", oneLine(err.Error()))
		return
	}
	stdout, stderr := strings.TrimRight(task.StdoutTail, "\n"), strings.TrimRight(task.StderrTail, "\n")
	if stdout == "" && stderr == "" {
		return
	}
	_, _ = fmt.Fprintln(w, "  output from your release command:")
	for _, line := range releaseOutputLines(stdout, stderr, task.OutputTruncated) {
		_, _ = fmt.Fprintf(w, "    %s\n", line)
	}
	if task.OutputTruncated {
		_, _ = fmt.Fprintln(w, "    (earlier output was truncated)")
	}
}

func releaseOutputLines(stdout, stderr string, truncated bool) []string {
	const keep = 20
	var lines []string
	for _, part := range []struct{ label, text string }{{"stdout", stdout}, {"stderr", stderr}} {
		if part.text == "" {
			continue
		}
		all := commandOutputLines(part.text, truncated)
		if len(all) > keep {
			all = all[len(all)-keep:]
		}
		for _, line := range all {
			// Deploys print this unasked, so it lands in CI logs: a
			// migration that echoed its DATABASE_URL showed the password
			// (production probe 2026-12-09).
			lines = append(lines, part.label+": "+redactCommandOutput(line))
		}
	}
	return lines
}
