package main

// Files a one-call desktop run left (ADR-20261215080439 amendment 8): saved
// with `sandbox desktop run --output-dir`, or later with `runs download`.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"

	"github.com/onebox-faas/faas/pkg/api"
)

const sandboxDesktopRunDownloadUsage = "usage: gregale sandbox desktop runs download <sandbox-id> <run-id> [--output-dir DIR]"

func cmdSandboxDesktopRunDownload(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox desktop runs download", flag.ContinueOnError)
	dir := fs.String("output-dir", ".", "directory to save the files in; made when it is missing")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 2 || *dir == "" {
		PrintUsage(os.Stderr, sandboxDesktopRunDownloadUsage, "sandbox-desktop")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	run, err := client.GetSandboxDesktopRun(ctx, positional[0], positional[1], "", 0, false)
	if err != nil {
		return printErr("Could not read the run", err)
	}
	if !api.SandboxDesktopRunEnded(run.State) {
		return printErr("The run has not ended", errors.New("its files are saved when it ends; it is "+run.State))
	}
	if len(run.Files) == 0 && run.FilesError == "" && !jsonOutput {
		printEmptyResult("files", "the run left none in /workspace/"+api.SandboxDesktopRunFilesDir, "")
		return 0
	}
	if err := saveSandboxDesktopRunFiles(ctx, client, run, *dir); err != nil {
		return printErr("Could not save the run's files", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(run))
	}
	return 0
}

// saveSandboxDesktopRunFiles saves the run's files under dir and names each
// on stderr. One that cannot be saved does not stop the others, and one that
// an earlier try saved is kept, so the same command finishes a broken
// download. A run whose files were lost is an error.
func saveSandboxDesktopRunFiles(ctx context.Context, client *api.Client, run api.SandboxDesktopRun, dir string) error {
	if run.FilesError != "" {
		return errors.New(run.FilesError)
	}
	if len(run.Files) == 0 {
		return nil
	}
	//nolint:forbidigo // the directory the caller named
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	var errs []error
	for _, f := range run.Files {
		done := "Saved"
		if savedSandboxDesktopRunFile(root, f) {
			done = "Already saved"
		} else if err := saveSandboxDesktopRunFile(ctx, client, run, f, root); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", oneLine(f.Name), err))
			continue
		}
		_, _ = fmt.Fprintf(os.Stderr, "%s %s (%d bytes)\n", done, oneLine(filepath.Join(dir, filepath.FromSlash(f.Name))), f.Size)
	}
	return errors.Join(errs...)
}

// savedSandboxDesktopRunFile reports whether root already holds the run's
// file, with its size and digest.
func savedSandboxDesktopRunFile(root *os.Root, f api.SandboxDesktopRunFile) bool {
	name := filepath.FromSlash(f.Name)
	if !api.ValidSandboxDesktopRunFileName(f.Name) || !filepath.IsLocal(name) {
		return false
	}
	if info, err := root.Stat(name); err != nil || !info.Mode().IsRegular() || info.Size() != f.Size {
		return false
	}
	file, err := root.Open(name)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	sum := sha256.New()
	_, err = io.Copy(sum, file)
	return err == nil && "sha256:"+hex.EncodeToString(sum.Sum(nil)) == f.SHA256
}

// saveSandboxDesktopRunFile downloads one file, checks it against the run's
// size and digest and gives it its name. The desktop chose that name, so it
// stays inside root, and an existing file is never replaced.
func saveSandboxDesktopRunFile(ctx context.Context, client *api.Client, run api.SandboxDesktopRun, f api.SandboxDesktopRunFile, root *os.Root) error {
	name := filepath.FromSlash(f.Name)
	if !api.ValidSandboxDesktopRunFileName(f.Name) || !filepath.IsLocal(name) {
		return errors.New("not a file name this computer can save")
	}
	if parent := path.Dir(f.Name); parent != "." {
		if err := root.MkdirAll(filepath.FromSlash(parent), 0o755); err != nil {
			return err
		}
	}
	dst, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if os.IsExist(err) {
			return errors.New("another file of that name is already there; choose another --output-dir")
		}
		return err
	}
	sum := sha256.New()
	_, err = client.DownloadSandboxDesktopRunFile(ctx, run.SandboxID, run.ID, f, io.MultiWriter(dst, sum))
	if closeErr := dst.Close(); err == nil {
		err = closeErr
	}
	if err == nil && "sha256:"+hex.EncodeToString(sum.Sum(nil)) != f.SHA256 {
		err = errors.New("the download does not match the run's digest; try again")
	}
	if err != nil {
		_ = root.Remove(name)
	}
	return err
}

// printSandboxDesktopRunFiles names an ended run's files and how to get
// them. dir is where they were saved, empty when they were not.
func printSandboxDesktopRunFiles(run api.SandboxDesktopRun, dir string) {
	if run.FilesError != "" {
		_, _ = fmt.Fprintf(os.Stderr, "Files were not saved: %s\n", run.FilesError)
	}
	if len(run.Files) > 0 && dir == "" {
		_, _ = fmt.Fprintln(os.Stderr, "Files:")
		for _, f := range run.Files {
			_, _ = fmt.Fprintf(os.Stderr, "  %s (%d bytes)\n", oneLine(f.Name), f.Size)
		}
		_, _ = fmt.Fprintf(os.Stderr, "Save them within %d days with: gregale sandbox desktop runs download %s %s\n",
			api.SandboxDesktopRunFilesRetentionDays, run.SandboxID, run.ID)
	}
	if run.FilesLeftOut > 0 {
		_, _ = fmt.Fprintf(os.Stderr, "%d more in the folder were not kept (at most %d files, and the plan's size)\n",
			run.FilesLeftOut, api.SandboxDesktopRunFilesMax)
	}
}
