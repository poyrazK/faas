package main

import (
	"bytes"
	"fmt"
	"io"
	"strings"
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

type testDeployCapture struct {
	out      io.Writer
	previous io.Writer
	buffer   *bytes.Buffer
	name     string
	started  time.Time
}

// beginTestDeployCapture redirects deploy output for one workload. out is
// where the run's own progress lines go. With --verbose or --json (whose
// deploy output already goes to stderr) nothing is captured.
func beginTestDeployCapture(out io.Writer, name string) *testDeployCapture {
	c := &testDeployCapture{out: out, name: name, started: time.Now()}
	if testVerboseDeploy || jsonOutput {
		return c
	}
	c.previous, c.buffer = osStdout, &bytes.Buffer{}
	osStdout = c.buffer
	_, _ = fmt.Fprintf(out, "  deploying %s…\n", name)
	return c
}

func (c *testDeployCapture) finish(ok bool) {
	if c.buffer == nil {
		return
	}
	osStdout = c.previous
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
