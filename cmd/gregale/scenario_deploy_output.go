package main

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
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

// lockedBuffer collects stdout and stderr together; the build log stream and
// the stage ticker can write from different goroutines.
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
	buffer         *lockedBuffer
	name           string
	started        time.Time
}

// beginTestDeployCapture redirects deploy output for one workload. out is
// where the run's own progress lines go. Both streams are captured: the build
// log goes to stdout, while packing, upload and recovery hints go to stderr,
// and a failed deploy's tail should show its error lines as well. With
// --verbose or --json (whose deploy output already goes to stderr) nothing
// is captured.
func beginTestDeployCapture(out io.Writer, name string) *testDeployCapture {
	c := &testDeployCapture{out: out, name: name, started: time.Now()}
	if testVerboseDeploy || jsonOutput {
		return c
	}
	c.previousStdout, c.previousStderr, c.buffer = osStdout, osStderr, &lockedBuffer{}
	osStdout, osStderr = c.buffer, c.buffer
	_, _ = fmt.Fprintf(out, "  deploying %s…\n", name)
	return c
}

func (c *testDeployCapture) finish(ok bool) {
	if c.buffer == nil {
		return
	}
	osStdout, osStderr = c.previousStdout, c.previousStderr
	if ok {
		_, _ = fmt.Fprintf(c.out, "  deployed %s (%s)\n", c.name, time.Since(c.started).Round(100*time.Millisecond))
		return
	}
	lines := strings.Split(strings.TrimRight(c.buffer.String(), "\n"), "\n")
	if len(lines) > testDeployFailureTailLines {
		lines = lines[len(lines)-testDeployFailureTailLines:]
	}
	_, _ = fmt.Fprintf(osStderr, "  deploy of %s failed; last %d lines (full output with --verbose):\n", c.name, len(lines))
	for _, line := range lines {
		_, _ = fmt.Fprintf(osStderr, "    %s\n", line)
	}
}
