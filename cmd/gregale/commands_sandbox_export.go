package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/onebox-faas/faas/pkg/api"
)

// cmdSandboxSessionExport downloads workspace content to a new local path.
// Using a temporary file keeps interrupted downloads from looking complete.
func cmdSandboxSessionExport(args []string) int {
	const usage = "usage: gregale sandbox session export <id> <path> --out PATH [--directory]"
	flags, positional := splitArgsForFlags(args, "directory")
	fs := newFlagSet("sandbox session export", flag.ContinueOnError)
	out := fs.String("out", "", "create a new local path here")
	directory := fs.Bool("directory", false, "export a directory and its contents")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 2 || *out == "" {
		PrintUsage(os.Stderr, usage, "sandbox-sessions")
		return 1
	}
	client, err := authedClientWithDeployTimeout(api.SandboxDataTimeout)
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	s, err := client.GetSandbox(ctx, positional[0])
	if err != nil {
		return printErr("Could not find the sandbox session", err)
	}
	if *directory {
		return exportSandboxDirectory(ctx, client, s, positional[1], *out)
	}
	f, err := os.CreateTemp(filepath.Dir(*out), ".gregale-sandbox-export-*")
	if err != nil {
		return printErr("Could not open the destination", err)
	}
	defer func() { _ = os.Remove(f.Name()) }()
	size, err := downloadSandboxExport(ctx, client, s, strings.TrimPrefix(positional[1], "/workspace/"), f)
	closeErr := f.Close()
	if err != nil {
		return printErr("Could not export the sandbox file", err)
	}
	if closeErr != nil {
		return printErr("Could not finish the local export", closeErr)
	}
	if err := os.Link(f.Name(), *out); err != nil {
		return printErr("Could not save the export to a new file", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"path": *out, "bytes": size}))
	}
	_, _ = fmt.Fprintf(osStdout, "Exported %s (%d bytes)\n", *out, size)
	return 0
}

func downloadSandboxExport(ctx context.Context, client *api.Client, session api.Sandbox, path string, dst io.Writer) (int64, error) {
	if session.Token == "" || session.CloseRequestedAt != nil {
		return 0, errors.New("the sandbox is no longer available")
	}
	query := url.Values{"path": {path}}
	target := client.BaseURL() + "/v1/sandboxes/" + url.PathEscape(session.ID) + "/files?" + query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+session.Token)
	downloader := *client.HTTPClient()
	downloader.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	downloader.Timeout = api.SandboxDataTimeout
	response, err := downloader.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("sandbox file download returned HTTP %d", response.StatusCode)
	}
	return io.Copy(dst, response.Body)
}
