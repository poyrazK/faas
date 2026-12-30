package main

// `gregale sandbox volume file delete|move`, `directory create` and `gregale sandbox volume
// diff` (ADR-20261228053000 amendment 1): a volume's files changed without a
// session, and two of its stored versions compared.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxVolumeDeleteFileUsage = "usage: gregale sandbox volume file delete <name> <path> [--recursive] [--no-wait] [--wait-timeout D]"
	sandboxVolumeMoveFileUsage   = "usage: gregale sandbox volume file move <name> <from> <to> [--no-wait] [--wait-timeout D]"
	sandboxVolumeMkdirUsage      = "usage: gregale sandbox volume directory create <name> <path> [--no-wait] [--wait-timeout D]"
	sandboxVolumeDiffUsage       = "usage: gregale sandbox volume diff <name> <from> [to] [--path PATH]"
)

// sandboxVolumeChange is one command that changes a volume's files.
type sandboxVolumeChange struct {
	name, usage string
	// args is how many positionals it takes, the volume first.
	args int
	// done and sent say what happened, with and without waiting for it.
	done, sent string
	recursive  bool
	send       func(ctx context.Context, c *Client, args []string, recursive bool) (api.SandboxVolumeUpload, error)
}

func cmdSandboxVolumeDeleteFile(args []string) int {
	return sandboxVolumeChange{name: "delete", usage: sandboxVolumeDeleteFileUsage, args: 2, recursive: true,
		done: "Deleted %s in version %s", sent: "Deleting %s; it is gone from the volume in a few seconds",
		send: func(ctx context.Context, c *Client, args []string, recursive bool) (api.SandboxVolumeUpload, error) {
			return c.DeleteSandboxVolumeFile(ctx, args[0], args[1], recursive)
		}}.run(args)
}

func cmdSandboxVolumeMoveFile(args []string) int {
	return sandboxVolumeChange{name: "move", usage: sandboxVolumeMoveFileUsage, args: 3,
		done: "Moved %s in version %s", sent: "Moving %s; it has moved in the volume in a few seconds",
		send: func(ctx context.Context, c *Client, args []string, _ bool) (api.SandboxVolumeUpload, error) {
			return c.MoveSandboxVolumeFile(ctx, args[0], args[1], args[2])
		}}.run(args)
}

func cmdSandboxVolumeMkdir(args []string) int {
	return sandboxVolumeChange{name: "mkdir", usage: sandboxVolumeMkdirUsage, args: 2,
		done: "Made %s in version %s", sent: "Making %s; it is in the volume in a few seconds",
		send: func(ctx context.Context, c *Client, args []string, _ bool) (api.SandboxVolumeUpload, error) {
			return c.MakeSandboxVolumeDirectory(ctx, args[0], args[1])
		}}.run(args)
}

func (c sandboxVolumeChange) run(args []string) int {
	flags, positional := splitArgsForFlags(args, "no-wait", "recursive")
	fs := newFlagSet("sandbox volume file "+c.name, flag.ContinueOnError)
	recursive := new(bool)
	if c.recursive {
		recursive = fs.Bool("recursive", false, "delete a directory with everything in it")
	}
	noWait := fs.Bool("no-wait", false, "return before the volume has the change")
	waitTimeout := fs.Duration("wait-timeout", 5*time.Minute, "maximum time to wait")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != c.args {
		PrintUsage(os.Stderr, c.usage, "sandbox-volumes")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), *waitTimeout)
	defer cancel()
	u, err := c.send(ctx, client, positional, *recursive)
	if err == nil && !*noWait {
		u, err = waitSandboxVolumeUpload(ctx, client, positional[0], u)
	}
	if err != nil {
		return printErr("Could not change the volume's files", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(u))
	}
	what := u.Path
	if u.ToPath != "" {
		what += " to " + u.ToPath
	}
	if u.State == api.SandboxVolumeUploadApplied {
		PrintOK(osStdout, c.done, what, u.Version)
		return 0
	}
	PrintOK(osStdout, c.sent, what)
	return 0
}

func cmdSandboxVolumeDiff(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox volume diff", flag.ContinueOnError)
	at := fs.String("path", "", "compare only this file or directory")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) < 2 || len(positional) > 3 {
		PrintUsage(os.Stderr, sandboxVolumeDiffUsage, "sandbox-volumes")
		return 1
	}
	to := ""
	if len(positional) == 3 {
		to = positional[2]
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	d, err := client.DiffSandboxVolume(context.Background(), positional[0], positional[1], to, *at)
	if err != nil {
		return printErr("Could not compare the versions", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(d))
	}
	for _, c := range d.Items {
		_, _ = fmt.Fprintln(osStdout, sandboxVolumeChangeLine(c))
	}
	if d.Truncated {
		_, _ = fmt.Fprintln(os.Stderr, "There may be more changes; compare one directory with --path.")
	} else if len(d.Items) == 0 {
		_, _ = fmt.Fprintf(osStdout, "No files differ between %s and %s.\n", d.From, d.To)
	}
	return 0
}

// sandboxVolumeChangeLine is one change as `git diff --name-status` prints
// them, with sizes. A session chose the names.
func sandboxVolumeChangeLine(c api.SandboxVolumeChange) string {
	mark, f := "M", c.To
	switch c.Change {
	case api.SandboxVolumeChangeAdded:
		mark = "A"
	case api.SandboxVolumeChangeRemoved:
		mark, f = "D", c.From
	}
	name := terminalSafe(c.Path)
	if f != nil && f.Type == "dir" {
		name += "/"
	}
	switch {
	case c.From != nil && c.To != nil && c.From.Type != c.To.Type:
		return fmt.Sprintf("%s  %s  (%s, was %s)", mark, name, c.To.Type, c.From.Type)
	case c.From != nil && c.To != nil && c.From.SizeBytes != c.To.SizeBytes && c.To.Type == "file":
		return fmt.Sprintf("%s  %s  (%s, was %s)", mark, name, sandboxSessionBytes(c.To.SizeBytes), sandboxSessionBytes(c.From.SizeBytes))
	case f != nil && f.Type == "file":
		return fmt.Sprintf("%s  %s  (%s)", mark, name, sandboxSessionBytes(f.SizeBytes))
	}
	return mark + "  " + name
}
