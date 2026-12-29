package main

// `gregale sandbox volume rollback` and `gregale sandbox volume file`
// (ADR-20261228053000): a volume made one of its stored versions again, and
// its files without a session.

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxVolumeRollbackUsage = "usage: gregale sandbox volume rollback <name> --to VERSION [--no-wait] [--wait-timeout D]"
	sandboxVolumeFilesUsage    = "usage: gregale sandbox volume file list <name> [path] [--version VERSION]"
	sandboxVolumeDownloadUsage = "usage: gregale sandbox volume file download <name> <path> [local-file|-] [--version VERSION]"
	sandboxVolumeUploadUsage   = "usage: gregale sandbox volume file upload <name> <local-file> <path> [--no-wait] [--wait-timeout D] | gregale sandbox volume file upload <name> <folder> [path] [--delete] [--wait-timeout D]"
)

// cmdSandboxVolumeRollback makes a volume one of its versions again and,
// unless --no-wait, waits until it is.
func cmdSandboxVolumeRollback(args []string) int {
	flags, positional := splitArgsForFlags(args, "no-wait")
	fs := newFlagSet("sandbox volume rollback", flag.ContinueOnError)
	to := fs.String("to", "", "the stored version (gregale sandbox volume version list)")
	noWait := fs.Bool("no-wait", false, "return before the rollback is stored")
	waitTimeout := fs.Duration("wait-timeout", 5*time.Minute, "maximum time to wait")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || *to == "" {
		PrintUsage(os.Stderr, sandboxVolumeRollbackUsage, "sandbox-volumes")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), *waitTimeout)
	defer cancel()
	v, err := client.RollbackSandboxVolume(ctx, positional[0], *to)
	if err != nil {
		return printErr("Could not roll the sandbox volume back", err)
	}
	// Already that version: nothing is stored, and nothing to wait for.
	if !*noWait && v.CopyFromVersion != "" {
		before := ""
		if v.LatestVersion != nil {
			before = v.LatestVersion.ID
		}
		if v, err = waitSandboxVolume(ctx, client, positional[0], v, func(v api.SandboxVolume) bool { return v.CopyFromVersion != "" }); err != nil {
			return printErr("The rollback is not stored yet", err)
		}
		if before != "" && v.LatestVersion != nil && v.LatestVersion.ID == before {
			return printErr("Could not roll the sandbox volume back", fmt.Errorf("version %s could not be read; the volume is unchanged", *to))
		}
	}
	return printSandboxVolume(v)
}

func cmdSandboxVolumeFiles(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox volume file list", flag.ContinueOnError)
	version := fs.String("version", "", "a stored version (default: the newest)")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) < 1 || len(positional) > 2 {
		PrintUsage(os.Stderr, sandboxVolumeFilesUsage, "sandbox-volumes")
		return 1
	}
	q := api.SandboxVolumeFileQuery{Path: "/", Version: *version}
	if len(positional) == 2 {
		q.Path = positional[1]
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	total := 0
	for {
		out, err := client.ListSandboxVolumeFiles(context.Background(), positional[0], q)
		if err != nil {
			return printErr("Could not list the volume's files", err)
		}
		total += len(out.Items)
		if code := printSandboxVolumeFiles(out.Items); code != 0 {
			return code
		}
		// Later pages come from the version the first one did.
		q.Version, q.Cursor = out.Version, out.NextCursor
		if q.Cursor == "" {
			break
		}
	}
	if total == 0 && !jsonOutput {
		printEmptyResult("files", "", "gregale sandbox volume file upload "+positional[0]+" LOCAL-FILE /PATH")
	}
	return 0
}

func printSandboxVolumeFiles(files []api.SandboxVolumeFile) int {
	if jsonOutput {
		return jsonOut(writeNDJSON(files))
	}
	for _, f := range files {
		// A session chose the names: quote what a terminal would act on.
		name := terminalSafe(f.Name)
		switch f.Type {
		case "dir":
			name += "/"
		case "symlink":
			name += " -> " + terminalSafe(f.Target)
		}
		_, _ = fmt.Fprintf(osStdout, "%s  %10s  %s  %s\n", f.Mode, sandboxSessionBytes(f.SizeBytes), f.ModifiedAt.UTC().Format(time.RFC3339), name)
	}
	return 0
}

func cmdSandboxVolumeDownload(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox volume file download", flag.ContinueOnError)
	version := fs.String("version", "", "a stored version (default: the newest)")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) < 2 || len(positional) > 3 {
		PrintUsage(os.Stderr, sandboxVolumeDownloadUsage, "sandbox-volumes")
		return 1
	}
	local := path.Base(positional[1])
	if len(positional) == 3 {
		local = positional[2]
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	q := api.SandboxVolumeFileQuery{Path: positional[1], Version: *version}
	if local == "-" {
		if _, _, err := client.DownloadSandboxVolumeFile(context.Background(), positional[0], q, osStdout); err != nil {
			return printErr("Could not download the file", err)
		}
		return 0
	}
	from, n, err := saveSandboxVolumeFile(client, positional[0], q, local)
	if err != nil {
		return printErr("Could not download the file", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"path": local, "size_bytes": n, "version": from}))
	}
	PrintOK(osStdout, "Saved %s (%s) from version %s", local, sandboxSessionBytes(n), from)
	return 0
}

// saveSandboxVolumeFile downloads to a new file at local; a download that
// fails leaves nothing.
func saveSandboxVolumeFile(client *Client, ref string, q api.SandboxVolumeFileQuery, local string) (version string, n int64, err error) {
	if local == "/" || local == "." {
		return "", 0, fmt.Errorf("%s names no file", q.Path)
	}
	if _, err := os.Lstat(local); err == nil {
		return "", 0, fmt.Errorf("%s exists; name another local file", local)
	}
	f, err := os.CreateTemp(filepath.Dir(local), ".gregale-volume-*")
	if err != nil {
		return "", 0, fmt.Errorf("create download file: %w", err)
	}
	defer func() { _ = f.Close(); _ = os.Remove(f.Name()) }()
	if version, n, err = client.DownloadSandboxVolumeFile(context.Background(), ref, q, f); err != nil {
		return "", n, err
	}
	if err := f.Close(); err != nil {
		return "", n, fmt.Errorf("write download: %w", err)
	}
	// A hard link refuses a file made meanwhile, and a symlink.
	if err := os.Link(f.Name(), local); err != nil {
		return "", n, fmt.Errorf("save download: %w", err)
	}
	return version, n, nil
}

func cmdSandboxVolumeUpload(args []string) int {
	flags, positional := splitArgsForFlags(args, "no-wait", "delete")
	fs := newFlagSet("sandbox volume file upload", flag.ContinueOnError)
	deleteExtra := fs.Bool("delete", false, "with a folder: also delete the files it does not have")
	noWait := fs.Bool("no-wait", false, "return before the file is in the volume")
	waitTimeout := fs.Duration("wait-timeout", 5*time.Minute, "maximum time to wait")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	folder := false
	if len(positional) > 1 {
		info, err := os.Stat(positional[1])
		folder = err == nil && info.IsDir()
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) > 3 || len(positional) < 2 || (len(positional) == 2 && !folder) || (folder && *noWait) {
		PrintUsage(os.Stderr, sandboxVolumeUploadUsage, "sandbox-volumes")
		return 1
	}
	if folder {
		return uploadSandboxVolumeFolder(positional[0], positional[1], append(positional, "/")[2], *deleteExtra, *waitTimeout)
	}
	if *deleteExtra {
		return printErr("Invalid upload options", errVolumeUploadFolderFlags)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), *waitTimeout)
	defer cancel()
	u, err := uploadSandboxVolumeFile(ctx, client, positional[0], positional[1], positional[2])
	if err == nil && !*noWait {
		u, err = waitSandboxVolumeUpload(ctx, client, positional[0], u)
	}
	if err != nil {
		return printErr("Could not upload the file", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(u))
	}
	if u.State == api.SandboxVolumeUploadApplied {
		PrintOK(osStdout, "Uploaded %s (%s) in version %s", u.Path, sandboxSessionBytes(u.SizeBytes), u.Version)
		return 0
	}
	PrintOK(osStdout, "Sent %s (%s); it is in the volume in a few seconds", u.Path, sandboxSessionBytes(u.SizeBytes))
	return 0
}

func uploadSandboxVolumeFile(ctx context.Context, client *Client, ref, local, remote string) (api.SandboxVolumeUpload, error) {
	f, err := openCustomerFile(local)
	if err != nil {
		return api.SandboxVolumeUpload{}, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	switch {
	case err != nil:
		return api.SandboxVolumeUpload{}, err
	case info.Size() > int64(api.SandboxVolumeUploadMaxBytes):
		return api.SandboxVolumeUpload{}, fmt.Errorf("%s is over %s; write larger files from a session that attaches the volume",
			local, sandboxSessionBytes(int64(api.SandboxVolumeUploadMaxBytes)))
	}
	return client.UploadSandboxVolumeFile(ctx, ref, remote, uint32(info.Mode().Perm()), io.LimitReader(f, info.Size()), info.Size())
}

func waitSandboxVolumeUpload(ctx context.Context, client *Client, ref string, u api.SandboxVolumeUpload) (api.SandboxVolumeUpload, error) {
	for u.State == api.SandboxVolumeUploadPending {
		select {
		case <-ctx.Done():
			return u, fmt.Errorf("it is sent but not in the volume yet; see gregale sandbox volume get %s", ref)
		case <-time.After(sandboxVolumePoll):
		}
		var err error
		if u, err = client.GetSandboxVolumeUpload(ctx, ref, u.ID); err != nil {
			return u, err
		}
	}
	if u.State == api.SandboxVolumeUploadFailed {
		return u, fmt.Errorf("%s: %s", u.Path, u.Error)
	}
	return u, nil
}
