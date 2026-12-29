package main

// `--file` of a desktop run (ADR-20261215080439 amendment 9): local files and
// directories the run's desktop starts with, sent as one workspace snapshot.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxrunfiles"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

// sandboxDesktopRunInputs lists the regular files of args, each a file or a
// directory that keeps its own name in /workspace, and the names the model is
// told of: args' own.
func sandboxDesktopRunInputs(args []string) (files []workspacearchive.File, names []string, err error) {
	seen := map[string]bool{}
	for _, arg := range args {
		abs, err := filepath.Abs(arg)
		if err != nil {
			return nil, nil, fmt.Errorf("--file %s: %w", arg, err)
		}
		name := filepath.Base(abs)
		if seen[name] {
			return nil, nil, fmt.Errorf("--file %s: another --file is named %s too; put them in one directory and name that", arg, name)
		}
		seen[name] = true
		if !api.ValidSandboxDesktopRunFileName(name) || name == api.SandboxDesktopRunFilesDir {
			return nil, nil, fmt.Errorf("--file %s: a run cannot start with a file of this name; rename it", arg)
		}
		found, err := sandboxDesktopRunInputFiles(abs, name)
		if err != nil {
			return nil, nil, fmt.Errorf("--file %s: %w", arg, err)
		}
		files, names = append(files, found...), append(names, name)
	}
	if len(names) > api.SandboxDesktopRunInputFilesMax {
		return nil, nil, fmt.Errorf("--file: at most %d; put them in one directory and name that", api.SandboxDesktopRunInputFilesMax)
	}
	return files, names, nil
}

// sandboxDesktopRunInputFiles is the file at root, or every regular file under
// it. A link in a directory is left out: it can point anywhere on this
// computer.
func sandboxDesktopRunInputFiles(root, name string) ([]workspacearchive.File, error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if info.Mode().IsRegular() {
		return []workspacearchive.File{localRunFile(root, name, info.Size())}, nil
	}
	if !info.IsDir() {
		return nil, errors.New("not a file or a directory")
	}
	var out []workspacearchive.File
	// A directory reached through a link is walked as the directory itself.
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return nil, err
	}
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if len(out) == api.SandboxArchiveEntriesMax {
			return errors.New("too many files")
		}
		out = append(out, localRunFile(p, path.Join(name, filepath.ToSlash(rel)), info.Size()))
		return nil
	})
	if err == nil && len(out) == 0 {
		err = errors.New("the directory has no files")
	}
	return out, err
}

func localRunFile(local, name string, size int64) workspacearchive.File {
	return workspacearchive.File{Name: name, Size: size, Open: func() (io.ReadCloser, error) { return openCustomerFile(local) }}
}

// uploadSandboxDesktopRunFiles sends args' files and points req at them.
func uploadSandboxDesktopRunFiles(ctx context.Context, client *api.Client, req *api.SandboxDesktopOneCallRunRequest, args []string) (api.SandboxSnapshot, error) {
	if len(args) == 0 {
		return api.SandboxSnapshot{}, nil
	}
	files, names, err := sandboxDesktopRunInputs(args)
	if err != nil {
		return api.SandboxSnapshot{}, err
	}
	snap, err := sandboxrunfiles.Upload(ctx, client, files)
	if err != nil {
		return snap, err
	}
	req.SnapshotID, req.Files = snap.ID, names
	return snap, nil
}
