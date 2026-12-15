// Command desktop-eval-mcp serves the desktop tools to an agent under
// evaluation (scripts/agent-eval/desktop_eval.py) over stdio. The desktop is
// the sandbox desktop image in a Docker container, local or on a host
// reached with ssh; the agent names it by sandbox_id, and only the one
// container given with -sandbox answers.
//
//	desktop-eval-mcp -sandbox gde-1 [-pixels|-tree-always] [-full-size] [-typed-credentials FILE] [-ssh ubuntu@host -ssh-key key.pem] [-sudo]
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

func main() {
	var d dockerDesktop
	pixels := flag.Bool("pixels", false, "leave out the accessibility tree and the element action")
	treeAlways := flag.Bool("tree-always", false, "answer every screenshot with the accessibility tree unless the agent says tree false (amendment 11 before 13)")
	fullSize := flag.Bool("full-size", false, "answer screenshots at the screen's size and take screen pixels (before amendment 16 scaled large screens)")
	oneStep := flag.Bool("one-step", false, "leave out action steps: one action per act call (before amendment 23)")
	noText := flag.Bool("no-text", false, "leave out find_text and clicks by text (before amendment 25)")
	noChooseFile := flag.Bool("no-choose-file", false, "leave out choose_file (before amendment 26)")
	typedFile := flag.String("typed-credentials", "", "a JSON file of the task's fixture typed credentials ([{name, value, sites, totp}]); type_secret types them")
	flag.StringVar(&d.sandbox, "sandbox", "", "the desktop container's name, the only sandbox_id that answers")
	flag.StringVar(&d.ssh, "ssh", "", "run docker on this ssh destination instead of locally")
	flag.StringVar(&d.sshKey, "ssh-key", "", "the ssh identity file")
	flag.BoolVar(&d.sudo, "sudo", false, "run docker with sudo")
	flag.Parse()
	// stdout is the MCP transport: logs go to stderr.
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	if d.sandbox == "" {
		logger.Error("desktop-eval-mcp: -sandbox is required")
		os.Exit(2)
	}
	var typed []mcpmanagement.DesktopEvalTypedCredential
	if *typedFile != "" {
		raw, err := os.ReadFile(*typedFile)
		if err == nil {
			err = json.Unmarshal(raw, &typed)
		}
		if err != nil {
			logger.Error("desktop-eval-mcp: read -typed-credentials", "err", err)
			os.Exit(2)
		}
	}
	s, err := mcpmanagement.NewDesktopEvalServer(mcpmanagement.DesktopEvalOptions{Exec: d.exec, PixelsOnly: *pixels, TreeAlways: *treeAlways, FullSize: *fullSize,
		OneStep: *oneStep, NoText: *noText, NoChooseFile: *noChooseFile, TypedCredentials: typed, Version: "eval"})
	if err != nil {
		logger.Error("desktop-eval-mcp: start", "err", err)
		os.Exit(1)
	}
	if err := s.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		logger.Error("desktop-eval-mcp: serve", "err", err)
		os.Exit(1)
	}
}

// dockerDesktop runs gregale-desktop with docker exec in one container.
type dockerDesktop struct {
	sandbox, ssh, sshKey string
	sudo                 bool
}

// notADesktop is the exit code the tools read as "not a desktop".
const notADesktop = 127

func (d dockerDesktop) exec(ctx context.Context, id string, cmd []string, env map[string]string, timeout time.Duration, maxOutput int) (mcpmanagement.DesktopExecResult, error) {
	if id != d.sandbox {
		return mcpmanagement.DesktopExecResult{ExitCode: notADesktop}, nil
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	argv := d.argv(id, cmd, env, timeout)
	c := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	var stdout, stderr limitedBuffer
	stdout.max, stderr.max = maxOutput, maxOutput
	c.Stdout, c.Stderr = &stdout, &stderr
	err := c.Run()
	res := mcpmanagement.DesktopExecResult{Stdout: stdout.String(), Stderr: stderr.String(), OutputTruncated: stdout.over || stderr.over}
	var exitErr *exec.ExitError
	switch {
	case ctx.Err() != nil:
		// The caller cancelled (or its own deadline passed): not the
		// desktop's timeout.
		return res, fmt.Errorf("run docker exec: %w", ctx.Err())
	case runCtx.Err() != nil:
		res.TimedOut = true
	case errors.As(err, &exitErr):
		res.ExitCode = exitErr.ExitCode()
	case err != nil:
		return res, fmt.Errorf("run docker exec: %w", err)
	}
	return res, nil
}

// argv is the docker exec command line, wrapped in ssh for a remote host.
// The command runs under timeout in the container: killing docker exec, or
// the ssh in front of it, does not stop what it started there.
func (d dockerDesktop) argv(id string, cmd []string, env map[string]string, timeout time.Duration) []string {
	docker := []string{"docker", "exec"}
	if d.sudo {
		docker = append([]string{"sudo", "-n"}, docker...)
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		docker = append(docker, "-e", k+"="+env[k])
	}
	// A little past the run's own deadline, which answers desktop_timeout
	// first; timeout passes the command's exit code (127: not a desktop).
	limit := []string{"timeout", "--kill-after=2", strconv.Itoa(int((timeout + 2*time.Second).Round(time.Second) / time.Second))}
	docker = append(append(append(docker, id), limit...), cmd...)
	if d.ssh == "" {
		return docker
	}
	quoted := make([]string, len(docker))
	for i, a := range docker {
		quoted[i] = shellQuote(a)
	}
	control := "/tmp/de-%C" // short: a Unix socket path is at most 104 bytes on macOS
	ssh := []string{"ssh", "-o", "BatchMode=yes", "-o", "ControlMaster=auto", "-o", "ControlPath=" + control, "-o", "ControlPersist=300"}
	if d.sshKey != "" {
		ssh = append(ssh, "-i", d.sshKey)
	}
	return append(ssh, d.ssh, "--", strings.Join(quoted, " "))
}

// shellQuote quotes s for a POSIX shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// limitedBuffer keeps the first max bytes written and notes more.
type limitedBuffer struct {
	bytes.Buffer
	max  int
	over bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.Len(); len(p) > room {
		b.over = true
		if room > 0 {
			b.Buffer.Write(p[:room])
		}
		return len(p), nil
	}
	return b.Buffer.Write(p)
}
