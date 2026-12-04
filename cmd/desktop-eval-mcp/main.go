// Command desktop-eval-mcp serves the desktop tools to an agent under
// evaluation (scripts/agent-eval/desktop_eval.py) over stdio. The desktop is
// the sandbox desktop image in a Docker container, local or on a host
// reached with ssh; the agent names it by sandbox_id, and only the one
// container given with -sandbox answers.
//
//	desktop-eval-mcp -sandbox gde-1 [-pixels|-tree-opt-in] [-ssh ubuntu@host -ssh-key key.pem] [-sudo]
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

func main() {
	var d dockerDesktop
	pixels := flag.Bool("pixels", false, "leave out the accessibility tree and the element action")
	treeOptIn := flag.Bool("tree-opt-in", false, "answer with the accessibility tree only when the agent asks for it (amendment 9 before 11)")
	flag.StringVar(&d.sandbox, "sandbox", "", "the desktop container's name, the only sandbox_id that answers")
	flag.StringVar(&d.ssh, "ssh", "", "run docker on this ssh destination instead of locally")
	flag.StringVar(&d.sshKey, "ssh-key", "", "the ssh identity file")
	flag.BoolVar(&d.sudo, "sudo", false, "run docker with sudo")
	flag.Parse()
	if d.sandbox == "" {
		log.Fatal("desktop-eval-mcp: -sandbox is required")
	}
	s, err := mcpmanagement.NewDesktopEvalServer(mcpmanagement.DesktopEvalOptions{Exec: d.exec, PixelsOnly: *pixels, TreeOptIn: *treeOptIn, Version: "eval"})
	if err != nil {
		log.Fatal(err)
	}
	if err := s.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		log.Fatal(err)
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
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	argv := d.argv(id, cmd, env)
	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	var stdout, stderr limitedBuffer
	stdout.max, stderr.max = maxOutput, maxOutput
	c.Stdout, c.Stderr = &stdout, &stderr
	err := c.Run()
	res := mcpmanagement.DesktopExecResult{Stdout: stdout.String(), Stderr: stderr.String(), OutputTruncated: stdout.over || stderr.over}
	var exitErr *exec.ExitError
	switch {
	case ctx.Err() != nil:
		res.TimedOut = true
	case errors.As(err, &exitErr):
		res.ExitCode = exitErr.ExitCode()
	case err != nil:
		return res, fmt.Errorf("run docker exec: %w", err)
	}
	return res, nil
}

// argv is the docker exec command line, wrapped in ssh for a remote host.
func (d dockerDesktop) argv(id string, cmd []string, env map[string]string) []string {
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
	docker = append(append(docker, id), cmd...)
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
