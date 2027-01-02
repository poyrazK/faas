package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const sandboxCLIBinDir = "/run/faas/cli-bin"

type sandboxCLIConn interface {
	io.ReadWriteCloser
	SetDeadline(time.Time) error
}

func runSandboxCLI(args []string, stdout, stderr io.Writer, dial func() (sandboxCLIConn, error)) int {
	const usage = "usage: gregale [--json] <whoami|status|deployments|logs> [--limit N]\n       gregale [--json] identity-token --audience AUDIENCE\n       gregale [--json] sign-request --authority HOST\n       gregale sandbox <info|service|checkpoint|extend|expose>; see gregale sandbox help"
	globalJSON := len(args) > 0 && args[0] == "--json"
	if globalJSON {
		args = args[1:]
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		_, _ = fmt.Fprintln(stdout, usage)
		return 0
	}
	if args[0] == "sandbox" {
		return newSandboxSelf(sandboxSelf{stdout: stdout, stderr: stderr, dialHost: dial, json: globalJSON}).run(args[1:])
	}
	if args[0] == sandboxproto.CLIInfo {
		_, _ = fmt.Fprintln(stderr, "use gregale sandbox info")
		return 2
	}
	req := sandboxproto.CLIRequest{Command: args[0]}
	fs := flag.NewFlagSet("gregale "+req.Command, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { _, _ = fmt.Fprintln(stderr, usage) }
	jsonOutput := fs.Bool("json", globalJSON, "write JSON")
	if req.Command == sandboxproto.CLIDeployments || req.Command == sandboxproto.CLILogs {
		fs.IntVar(&req.Limit, "limit", 20, "maximum rows to return")
	}
	if req.Command == sandboxproto.CLIIdentityToken {
		fs.StringVar(&req.Audience, "audience", "", "who the token is for, such as sts.amazonaws.com")
	}
	if req.Command == sandboxproto.CLISignRequest {
		fs.StringVar(&req.Authority, "authority", "", "the https host the request goes to, such as shop.example.com")
	}
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fs.Usage()
		return 2
	}
	if err := req.Validate(); err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 2
	}
	reply, err := requestSandboxCLI(req, dial)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gregale: sandbox CLI unavailable: %v\n", err)
		return 1
	}
	if reply.Error != "" {
		_, _ = fmt.Fprintf(stderr, "gregale: %s\n", reply.Error)
		return 1
	}
	if *jsonOutput {
		if err := json.NewEncoder(stdout).Encode(reply); err != nil {
			_, _ = fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	printSandboxCLI(stdout, req.Command, reply)
	return 0
}

func requestSandboxCLI(req sandboxproto.CLIRequest, dial func() (sandboxCLIConn, error)) (sandboxproto.CLIReply, error) {
	return requestSandboxCLIWithin(req, dial, sandboxproto.CLITimeout)
}

func requestSandboxCLIWithin(req sandboxproto.CLIRequest, dial func() (sandboxCLIConn, error), timeout time.Duration) (sandboxproto.CLIReply, error) {
	var reply sandboxproto.CLIReply
	conn, err := dial()
	if err != nil {
		return reply, err
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return reply, err
	}
	if err := sandboxproto.WriteCLIRequest(conn, req); err != nil {
		return reply, err
	}
	err = json.NewDecoder(io.LimitReader(conn, sandboxproto.CLIMaxReplyBytes)).Decode(&reply)
	return reply, err
}

func printSandboxCLI(out io.Writer, command string, reply sandboxproto.CLIReply) {
	switch command {
	case sandboxproto.CLIIdentityToken:
		// The token alone, so a script can redirect it to a file.
		if reply.IdentityToken != nil {
			_, _ = fmt.Fprintln(out, reply.IdentityToken.AccessToken)
		}
	case sandboxproto.CLISignRequest:
		// As curl -H @- reads them.
		if h := reply.SignedRequest; h != nil {
			_, _ = fmt.Fprintf(out, "Signature-Agent: %s\nSignature-Input: %s\nSignature: %s\n", h.Agent, h.Input, h.Signature)
		}
	case sandboxproto.CLIWhoami:
		_, _ = fmt.Fprintf(out, "Sandbox %s\n", reply.SandboxID)
		if reply.App != nil {
			_, _ = fmt.Fprintf(out, "App %s (read-only)\n", reply.App.Slug)
		}
	case sandboxproto.CLIStatus:
		_, _ = fmt.Fprintf(out, "%s  %s", reply.App.Slug, reply.App.Status)
		if reply.App.Environment != "" {
			_, _ = fmt.Fprintf(out, "  %s", reply.App.Environment)
		}
		_, _ = fmt.Fprintln(out)
		if reply.App.LiveDeployment != nil {
			d := reply.App.LiveDeployment
			_, _ = fmt.Fprintf(out, "Live deployment %s\n", d.ID)
		} else {
			_, _ = fmt.Fprintln(out, "No live deployment")
		}
	case sandboxproto.CLIDeployments:
		if len(reply.Recent) == 0 {
			_, _ = fmt.Fprintln(out, "No deployments")
		}
		for _, d := range reply.Recent {
			_, _ = fmt.Fprintf(out, "%s  %s  %s  %s\n", d.ID, d.Status, d.Environment, d.CreatedAt.UTC().Format(time.RFC3339))
		}
	case sandboxproto.CLILogs:
		if d := reply.LogDeployment; d != nil {
			_, _ = fmt.Fprintf(out, "Deployment %s  %s\n", d.ID, d.Environment)
		}
		if len(reply.Logs) == 0 {
			_, _ = fmt.Fprintln(out, "No deployment logs")
		}
		for _, line := range reply.Logs {
			prefix := fmt.Sprintf("%s  %s  ", line.WrittenAt.UTC().Format(time.RFC3339), safetext.Terminal(line.Stream))
			_ = safetext.WriteTerminalLines(out, prefix, line.Line)
		}
	}
}
