package main

// `gregale sandbox sdk` lists and downloads the sandbox SDK package files
// (ADR-20261027090013 §12, amendment 2026-12-17): the E2B-compatible clients
// and the framework adapters, served to beta accounts while the packages
// are on no public registry.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxSDKUsage         = "usage: gregale sandbox sdk <list|download>"
	sandboxSDKListUsage     = "usage: gregale sandbox sdk list"
	sandboxSDKDownloadUsage = "usage: gregale sandbox sdk download [--dir DIR] [--kind npm|python] [NAME]..."
)

func cmdSandboxSDK(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, sandboxSDKUsage, "sandbox-sdk")
		return 1
	}
	switch args[0] {
	case subList:
		if len(args) != 1 {
			PrintUsage(os.Stderr, sandboxSDKListUsage, "sandbox-sdk")
			return 1
		}
		return cmdSandboxSDKList()
	case "download":
		return cmdSandboxSDKDownload(args[1:])
	}
	PrintUsage(os.Stderr, sandboxSDKUsage, "sandbox-sdk")
	return 1
}

func cmdSandboxSDKList() int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	sdk, err := client.SandboxSDK(context.Background())
	if err != nil {
		return printErr("Could not list the sandbox SDK files", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(sdk))
	}
	_, _ = fmt.Fprintf(osStdout, "Sandbox SDK %s\n", sdk.Version)
	for _, f := range sdk.Files {
		_, _ = fmt.Fprintf(osStdout, "  %-7s %-52s %s\n", f.Kind, f.Name, formatIECBytes(f.SizeBytes))
	}
	return 0
}

func cmdSandboxSDKDownload(args []string) int {
	fs := newFlagSet("sandbox sdk download", flag.ContinueOnError)
	dir := fs.String("dir", ".", "write the files into this directory")
	kind := fs.String("kind", "", "only the npm or the python files")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	// Positionals are file names; a flag after one would read as a name.
	for _, a := range fs.Args() {
		if strings.HasPrefix(a, "-") {
			printCommandValidation(os.Stderr, "put flags before file names: %s\n", a)
			return 1
		}
	}
	if *kind != "" && *kind != "npm" && *kind != "python" {
		PrintUsage(os.Stderr, sandboxSDKDownloadUsage, "sandbox-sdk")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	sdk, err := client.SandboxSDK(context.Background())
	if err != nil {
		return printErr("Could not list the sandbox SDK files", err)
	}
	files, problem := sandboxSDKSelect(sdk.Files, *kind, fs.Args())
	if problem != "" {
		printCommandValidation(os.Stderr, "%s\n", problem)
		return 1
	}
	if err := os.MkdirAll(*dir, 0o755); err != nil {
		return printErr("Could not create "+*dir, err)
	}
	var wrote []string
	for _, f := range files {
		path, err := sandboxSDKFetch(client, *dir, f)
		if err != nil {
			return printErr("Could not download "+f.Name, err)
		}
		wrote = append(wrote, path)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"version": sdk.Version, "files": wrote}))
	}
	PrintOK(osStdout, fmt.Sprintf("Downloaded %d sandbox SDK file(s), version %s, checksums verified", len(wrote), sdk.Version))
	for _, p := range wrote {
		_, _ = fmt.Fprintf(osStdout, "  %s\n", p)
	}
	return 0
}

// sandboxSDKSelect picks the files by kind and name; no names is every file.
func sandboxSDKSelect(all []api.SandboxSDKFile, kind string, names []string) ([]api.SandboxSDKFile, string) {
	var out []api.SandboxSDKFile
	for _, f := range all {
		if kind == "" || f.Kind == kind {
			out = append(out, f)
		}
	}
	if len(names) == 0 {
		return out, ""
	}
	var picked []api.SandboxSDKFile
	for _, name := range names {
		found := false
		for _, f := range out {
			if f.Name == name {
				picked, found = append(picked, f), true
			}
		}
		if !found {
			return nil, fmt.Sprintf("no sandbox SDK file %q; `gregale sandbox sdk list` names them", name)
		}
	}
	return picked, ""
}

// sandboxSDKFetch downloads f into dir and checks its size and SHA-256
// before the file takes its name.
func sandboxSDKFetch(client *api.Client, dir string, f api.SandboxSDKFile) (string, error) {
	if f.Name != filepath.Base(f.Name) || strings.HasPrefix(f.Name, ".") {
		return "", fmt.Errorf("refusing file name %q", f.Name)
	}
	var buf bytes.Buffer
	if _, err := client.DownloadSandboxSDKFile(context.Background(), f.Name, &buf); err != nil {
		return "", err
	}
	sum := sha256.Sum256(buf.Bytes())
	if got := hex.EncodeToString(sum[:]); got != f.SHA256 || int64(buf.Len()) != f.SizeBytes {
		return "", fmt.Errorf("checksum mismatch: got sha256 %s (%d bytes), want %s (%d bytes)", got, buf.Len(), f.SHA256, f.SizeBytes)
	}
	path := filepath.Join(dir, f.Name)
	tmp, err := os.CreateTemp(dir, ".sandbox-sdk-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return "", err
	}
	return path, os.Rename(tmp.Name(), path)
}
