package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

const sandboxImportUsage = "usage: gregale sandbox session import <id> <local-directory> --to WORKSPACE_DIRECTORY"

func cmdSandboxSessionImport(args []string) int {
	fs := newFlagSet("sandbox session import", flag.ContinueOnError)
	to := fs.String("to", "", "new directory inside the sandbox workspace")
	flags, positional := splitArgsForFlags(args)
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 2 || *to == "" {
		PrintUsage(os.Stderr, sandboxImportUsage, "sandbox-sessions")
		return 1
	}
	rel, inside := sandboxproto.WorkspacePath("/workspace", *to)
	if !inside || rel == "." {
		return printErr("Invalid import destination", errors.New("choose a new directory inside /workspace"))
	}
	client, err := authedClientWithDeployTimeout(api.SandboxDataTimeout)
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	file, err := openSandboxImportArchive(ctx, positional[1])
	if err != nil {
		return printErr("Could not prepare the directory", err)
	}
	defer func() { _ = os.Remove(file.Name()) }()
	defer func() { _ = file.Close() }()
	session, err := client.GetSandbox(ctx, positional[0])
	if err == nil {
		session, err = resumePausedSandbox(ctx, client, session, "")
	}
	if err == nil {
		session, err = sandboxReadyForCommands(ctx, client, session)
	}
	if err != nil {
		return printErr("Could not reach the sandbox session", err)
	}
	out, err := client.ImportSandboxWorkspace(ctx, session.ID, session.Token, rel, file)
	if err != nil {
		return printErr("Could not import the directory", err)
	}
	return printDirectoryTransfer("Imported", "/workspace/"+rel, out.Bytes, &out.Entries, "")
}

// Keep the local staging archive within the largest supported workspace cap.
func sandboxTransferMaxBytes() int64 {
	return int64(api.SandboxWorkspaceArchiveMaxMB[api.PlanScale.PlanIndex()]) << 20
}

func openSandboxImportArchive(ctx context.Context, source string) (*os.File, error) {
	f, err := os.CreateTemp("", "gregale-workspace-import-*")
	if err != nil {
		return nil, err
	}
	w := &sandboxArchiveWriter{ctx: ctx, w: f, left: sandboxTransferMaxBytes()}
	if err := workspacearchive.Create(w, source, sandboxTransferMaxBytes(), api.SandboxArchiveEntriesMax); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return nil, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return nil, err
	}
	return f, nil
}

type sandboxArchiveWriter struct {
	ctx  context.Context
	w    io.Writer
	left int64
}

func (w *sandboxArchiveWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if int64(len(p)) > w.left {
		return 0, errors.New("workspace archive exceeds the maximum compressed size")
	}
	n, err := w.w.Write(p)
	w.left -= int64(n)
	return n, err
}

func exportSandboxDirectory(ctx context.Context, client *Client, sb api.Sandbox, directory, destination string) int {
	rel, inside := sandboxproto.WorkspacePath("/workspace", directory)
	if !inside || directory == "" {
		return printErr("Invalid export source", errors.New("choose a directory inside /workspace"))
	}
	if sb.Token == "" || sb.CloseRequestedAt != nil {
		return printErr("Could not export the directory", errors.New("the sandbox is no longer available"))
	}
	target, err := openSandboxArchiveDestination(destination)
	if err != nil {
		return printErr("Could not open the export destination", err)
	}
	defer func() { _ = target.parent.Close() }()
	return exportSandboxArchive(ctx, client, sb, rel, target)
}

type sandboxArchiveDestination struct {
	parent *os.Root
	name   string
	path   string
}

func openSandboxArchiveDestination(destination string) (*sandboxArchiveDestination, error) {
	absolute, err := filepath.Abs(destination)
	if err != nil {
		return nil, err
	}
	parent, err := os.OpenRoot(filepath.Dir(absolute))
	if err != nil {
		return nil, fmt.Errorf("open the destination's parent: %w", err)
	}
	name := filepath.Base(absolute)
	_, err = parent.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return &sandboxArchiveDestination{parent: parent, name: name, path: destination}, nil
	}
	_ = parent.Close()
	if err == nil {
		err = fs.ErrExist
	}
	return nil, fmt.Errorf("open destination %q: %w", destination, err)
}

func exportSandboxArchive(ctx context.Context, client *Client, sb api.Sandbox, rel string, target *sandboxArchiveDestination) int {
	snap, err := client.PersistSandboxWorkspace(ctx, sb.ID, sb.Token, rel)
	if err != nil {
		return printErr("Could not prepare a workspace archive", err)
	}
	if snap.SnapshotID == "" {
		return printErr("Could not prepare a workspace archive", errors.New("the gateway returned no snapshot ID"))
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := client.DeleteSandboxSnapshot(cleanup, snap.SnapshotID); err != nil {
			_, _ = fmt.Fprintln(osStderr, "The temporary workspace snapshot could not be removed. It will expire under the account's snapshot retention policy.")
		}
	}()
	if err := target.download(ctx, client, &snap); err != nil {
		return printErr("Could not download the workspace archive", err)
	}
	return printDirectoryTransfer("Exported", target.path, snap.Bytes, &snap.Entries, snap.SHA256)
}

// sandboxArchiveLink binds the signed link to the receipt returned by the
// job or workspace persist operation.
func sandboxArchiveLink(ctx context.Context, client *Client, snap *api.PersistSandboxWorkspaceResponse) (api.SandboxArchiveLink, error) {
	if snap == nil || snap.SnapshotID == "" {
		return api.SandboxArchiveLink{}, errors.New("no saved archive is available")
	}
	link, err := client.CreateSandboxArchiveLink(ctx, snap.SnapshotID)
	if err != nil {
		return link, err
	}
	if _, err := api.ValidateSandboxArchiveLink(link); err != nil || link.SnapshotID != snap.SnapshotID ||
		link.Bytes != snap.Bytes || link.SHA256 != snap.SHA256 {
		return link, errors.New("the download link did not match the archive receipt")
	}
	return link, nil
}

func (d *sandboxArchiveDestination) download(ctx context.Context, client *Client, snap *api.PersistSandboxWorkspaceResponse) error {
	link, err := sandboxArchiveLink(ctx, client, snap)
	if err != nil {
		return err
	}
	stage := ".gregale-workspace-export-" + uuid.NewString()
	if err := d.parent.Mkdir(stage, 0o700); err != nil {
		return fmt.Errorf("stage the archive: %w", err)
	}
	defer func() {
		if stage != "" {
			_ = d.parent.RemoveAll(stage)
		}
	}()
	if err := extractSandboxArchive(ctx, client, link, d.parent, stage); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := workspacearchive.Publish(d.parent, stage, d.name); err != nil {
		return fmt.Errorf("publish directory %q: %w", d.path, err)
	}
	stage = ""
	return nil
}

func extractSandboxArchive(ctx context.Context, client *Client, link api.SandboxArchiveLink, parent *os.Root, stage string) error {
	root, err := parent.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return readCLISandboxArchive(ctx, client, link, func(r io.Reader) error {
		return workspacearchive.Extract(r, root, sandboxTransferMaxBytes(), api.SandboxArchiveEntriesMax)
	})
}

func readCLISandboxArchive(ctx context.Context, client *Client, link api.SandboxArchiveLink, read func(io.Reader) error) error {
	if link.Bytes <= 0 || link.Bytes > sandboxTransferMaxBytes() {
		return errors.New("invalid workspace archive size")
	}
	body, err := client.OpenSandboxArchive(ctx, link)
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	err = workspacearchive.ReadVerified(body, link.Bytes, link.SHA256, read)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func printDirectoryTransfer(verb, directory string, bytes int64, entries *int64, checksum string) int {
	if jsonOutput {
		view := struct {
			Path    string `json:"path"`
			Bytes   int64  `json:"bytes"`
			Entries *int64 `json:"entries,omitempty"`
			SHA256  string `json:"sha256,omitempty"`
		}{directory, bytes, entries, checksum}
		return jsonOut(writeJSON(view))
	}
	if entries == nil {
		_, _ = fmt.Fprintf(osStdout, "%s %s (%d bytes)\n", verb, directory, bytes)
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "%s %s (%d entries, %d bytes)\n", verb, directory, *entries, bytes)
	return 0
}
