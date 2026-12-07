package main

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode"
)

// testVerboseDeploy streams every test workload's full deploy output
// (`gregale test --verbose`). By default a run prints one line per workload:
// a two-request scenario across three profiles printed ~780 lines of build
// logs and release hints for apps the run destroys seconds later
// (`gregale release verify`, `release resume`).
var testVerboseDeploy bool

// testDeployFailureTailLines is how much captured deploy output a failed
// deploy shows; the full log stays available with --verbose.
const testDeployFailureTailLines = 40

// testDeployProgressPrefixes are the stderr lines a successful test deploy
// leaves out: routine progress, and the release hints for an app the run
// destroys. Every other stderr line (secret-scan findings, stream warnings)
// is shown even when the deploy succeeds.
var testDeployProgressPrefixes = []string{"packing ", "uploading source", "Recovery: "}

// lockedBuffer collects output that the build log stream and the stage
// ticker can write from different goroutines.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type testDeployCapture struct {
	out            io.Writer
	previousStdout io.Writer
	previousStderr io.Writer
	combined       *lockedBuffer // both streams, in order, for a failure's tail
	stderr         *lockedBuffer // stderr alone, for warnings on success
	captured       bool
	name           string
	started        time.Time
}

// beginTestDeployCapture redirects deploy output for one workload. out is
// where the run's own progress lines go. Both streams are captured: the build
// log goes to stdout, while packing, upload and recovery hints go to stderr,
// and a failed deploy's tail should show its error lines as well. With
// --verbose or --json (whose deploy output already goes to stderr) nothing
// is captured. Call restore in a defer around the deploy so a panic cannot
// leave the run's output pointed at the buffer.
func beginTestDeployCapture(out io.Writer, name string) *testDeployCapture {
	c := &testDeployCapture{out: out, name: name, started: time.Now()}
	if testVerboseDeploy || jsonOutput {
		return c
	}
	c.previousStdout, c.previousStderr = osStdout, osStderr
	c.combined, c.stderr = &lockedBuffer{}, &lockedBuffer{}
	osStdout, osStderr = c.combined, io.MultiWriter(c.combined, c.stderr)
	c.captured = true
	_, _ = fmt.Fprintf(out, "  deploying %s…\n", name)
	return c
}

// restore points stdout and stderr back at the run's writers. It is safe to
// call more than once.
func (c *testDeployCapture) restore() {
	if !c.captured {
		return
	}
	osStdout, osStderr = c.previousStdout, c.previousStderr
	c.captured = false
}

func (c *testDeployCapture) finish(ok bool) {
	if c.combined == nil {
		return
	}
	c.restore()
	if ok {
		_, _ = fmt.Fprintf(c.out, "  deployed %s (%s)\n", c.name, time.Since(c.started).Round(100*time.Millisecond))
		for _, line := range testDeployWarnings(c.stderr.String()) {
			_, _ = fmt.Fprintf(osStderr, "    %s\n", line)
		}
		return
	}
	lines := strings.Split(strings.TrimRight(c.combined.String(), "\n"), "\n")
	if len(lines) > testDeployFailureTailLines {
		lines = lines[len(lines)-testDeployFailureTailLines:]
	}
	_, _ = fmt.Fprintf(osStderr, "  deploy of %s failed; last %d lines (full output with --verbose):\n", c.name, len(lines))
	for _, line := range lines {
		_, _ = fmt.Fprintf(osStderr, "    %s\n", line)
	}
}

// testDeployWarnings keeps the stderr lines of a successful deploy that are
// not routine progress. A status line may start with a terminal glyph.
func testDeployWarnings(stderr string) []string {
	var warnings []string
	for _, line := range strings.Split(stderr, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		text := strings.TrimLeftFunc(line, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r)
		})
		progress := false
		for _, prefix := range testDeployProgressPrefixes {
			if strings.HasPrefix(text, prefix) {
				progress = true
				break
			}
		}
		if !progress {
			warnings = append(warnings, line)
		}
	}
	return warnings
}
