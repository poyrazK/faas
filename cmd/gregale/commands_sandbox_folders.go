package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const (
	sandboxFolderUsage      = "usage: gregale sandbox session folder <save|mount> [args]"
	sandboxFolderSaveUsage  = "usage: gregale sandbox session folder save <id> <path>"
	sandboxFolderMountUsage = "usage: gregale sandbox session folder mount <id> <snapshot-id> --to WORKSPACE_DIRECTORY"
)

func cmdSandboxSessionFolder(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "save":
			return cmdSandboxSessionFolderSave(args[1:])
		case "mount":
			return cmdSandboxSessionFolderMount(args[1:])
		}
	}
	PrintUsage(os.Stderr, sandboxFolderUsage, "sandbox-sessions")
	return 1
}

// cmdSandboxSessionFolderSave keeps one workspace folder as a snapshot.
func cmdSandboxSessionFolderSave(args []string) int {
	fs := newFlagSet("sandbox session folder save", flag.ContinueOnError)
	flags, positional := splitArgsForFlags(args)
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 2 {
		PrintUsage(os.Stderr, sandboxFolderSaveUsage, "sandbox-sessions")
		return 1
	}
	rel, inside := sandboxproto.WorkspacePath("/workspace", positional[1])
	if !inside {
		return printErr("Invalid folder", errors.New("choose a directory inside /workspace"))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	client, session, code := sandboxFolderSession(ctx, positional[0])
	if code != 0 {
		return code
	}
	snap, err := client.PersistSandboxWorkspace(ctx, session.ID, session.Token, rel)
	if err != nil {
		return printErr("Could not save the folder", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(snap))
	}
	_, _ = fmt.Fprintf(osStderr, "Saved %s (%d bytes compressed, kept until %s)\n", positional[1], snap.Bytes, snap.ExpiresAt.Format("2006-01-02"))
	_, _ = fmt.Fprintln(osStdout, snap.SnapshotID)
	return 0
}

// cmdSandboxSessionFolderMount unpacks a saved folder into a session.
func cmdSandboxSessionFolderMount(args []string) int {
	fs := newFlagSet("sandbox session folder mount", flag.ContinueOnError)
	to := fs.String("to", "", "new or empty directory inside the sandbox workspace")
	flags, positional := splitArgsForFlags(args)
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 2 || *to == "" {
		PrintUsage(os.Stderr, sandboxFolderMountUsage, "sandbox-sessions")
		return 1
	}
	req := api.MountSandboxFolderRequest{SnapshotID: positional[1], Path: *to}
	if _, prob := req.Validate(); prob != nil {
		return printErr("Invalid folder mount", prob)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	client, session, code := sandboxFolderSession(ctx, positional[0])
	if code != 0 {
		return code
	}
	out, err := client.MountSandboxFolder(ctx, session.ID, req)
	if err != nil {
		return printErr("Could not mount the folder", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	_, _ = fmt.Fprintf(osStderr, "Mounted %s at %s\n", out.SnapshotID, out.Path)
	return 0
}

func sandboxFolderSession(ctx context.Context, id string) (*Client, api.Sandbox, int) {
	client, err := authedClientWithDeployTimeout(api.SandboxDataTimeout)
	if err != nil {
		return nil, api.Sandbox{}, printErr("Not logged in", err)
	}
	session, err := client.GetSandbox(ctx, id)
	if err == nil {
		session, err = resumePausedSandbox(ctx, client, session, "")
	}
	if err == nil {
		session, err = sandboxReadyForCommands(ctx, client, session)
	}
	if err != nil {
		return nil, session, printErr("Could not reach the sandbox session", err)
	}
	return client, session, 0
}
