package main

// Browser logins in and out of a session in Playwright's storageState
// format (ADR-20261206194509): `gregale sandbox browser load-state`,
// `save-state` and `session create --storage-state`. The file moves through
// the session's files API into a temporary workspace file and an action
// imports or exports it; Gregale never keeps it (§5).

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxBrowserLoadStateUsage = "usage: gregale sandbox browser state import <sandbox-id> <file|->"
	sandboxBrowserSaveStateUsage = "usage: gregale sandbox browser state export <sandbox-id> [--output FILE]"
	// sandboxStorageStateWait bounds the wait for a new session to run
	// before its storage state is loaded.
	sandboxStorageStateWait = 3 * time.Minute
)

func cmdSandboxBrowserLoadState(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox browser load-state", flag.ContinueOnError)
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 2 {
		PrintUsage(os.Stderr, sandboxBrowserLoadStateUsage, "sandbox-browser")
		return 1
	}
	data, err := readStorageStateFile(positional[1])
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := loadSandboxStorageState(context.Background(), client, positional[0], data)
	if err != nil {
		return printErr("Could not load the storage state", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	printStorageStateLoaded(positional[0], out)
	return 0
}

func cmdSandboxBrowserSaveState(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox browser save-state", flag.ContinueOnError)
	output := fs.String("output", "", "write the storage state to this file (mode 0600) instead of stdout")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 {
		PrintUsage(os.Stderr, sandboxBrowserSaveStateUsage, "sandbox-browser")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	data, out, err := saveSandboxStorageState(context.Background(), client, positional[0])
	if err != nil {
		return printErr("Could not save the storage state", err)
	}
	if *output == "" {
		_, _ = osStdout.Write(data)
		_, _ = fmt.Fprintln(osStdout)
	} else if err := os.WriteFile(*output, data, 0o600); err != nil {
		return printErr("Could not write the storage state", err)
	}
	_, _ = fmt.Fprintf(os.Stderr, "Saved %d cookies and localStorage of %d origins. The file holds logins: keep it like a password.\n",
		out.Cookies, out.Origins)
	if out.OriginsLeft > 0 {
		_, _ = fmt.Fprintf(os.Stderr, "%d less recently visited origins did not fit the action's time; their localStorage is not in the file.\n", out.OriginsLeft)
	}
	return 0
}

// readStorageStateFile reads a storageState file, or stdin for "-", within
// the limit.
func readStorageStateFile(name string) ([]byte, error) {
	var r io.Reader = os.Stdin
	if name != "-" {
		f, err := openCustomerFile(name)
		if err != nil {
			return nil, err
		}
		defer func() { _ = f.Close() }()
		r = f
	}
	data, err := io.ReadAll(io.LimitReader(r, int64(api.SandboxBrowserStorageStateMaxBytes)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > api.SandboxBrowserStorageStateMaxBytes {
		return nil, fmt.Errorf("the storage state is over %d MiB (see %s)", api.SandboxBrowserStorageStateMaxBytes>>20, api.SandboxBrowserDocsURL)
	}
	if !json.Valid(data) {
		return nil, errors.New("the storage state is not JSON; write it with Playwright's context.storageState() or save-state")
	}
	return data, nil
}

// sandboxStorageStateTemp is a fresh temporary workspace path for a storage
// state file.
func sandboxStorageStateTemp() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return api.SandboxBrowserStorageStateTempPrefix + hex.EncodeToString(b) + ".json"
}

// runningSandboxToken waits for the session to run and answers its token.
func runningSandboxToken(ctx context.Context, client *api.Client, id string) (string, error) {
	sb, err := waitSandboxSession(ctx, client, id, "running", sandboxStorageStateWait)
	if err != nil {
		return "", err
	}
	if sb.Token == "" {
		return "", fmt.Errorf("the session is %s and takes no files", sb.State)
	}
	return sb.Token, nil
}

// removeSandboxTemp deletes a temporary workspace file, best effort.
func removeSandboxTemp(ctx context.Context, client *api.Client, id, token, path string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	_, _ = client.SandboxData(ctx, id, token, http.MethodPost, "/files:remove", nil, map[string]any{"path": path})
}

// loadSandboxStorageState writes data into the session's workspace and
// imports it, the action deleting the file once read.
func loadSandboxStorageState(ctx context.Context, client *api.Client, id string, data []byte) (api.SandboxBrowserStorageStateImported, error) {
	var out api.SandboxBrowserStorageStateImported
	token, err := runningSandboxToken(ctx, client, id)
	if err != nil {
		return out, err
	}
	path := sandboxStorageStateTemp()
	if _, err := client.WriteSandboxFile(ctx, id, token, path, data, true); err != nil {
		return out, err
	}
	raw, err := sandboxActionResult(ctx, client, id, api.SandboxActionRequest{Kind: api.SandboxBrowserActionStorageStateImport,
		StorageState: &api.SandboxBrowserStorageState{Path: path, Remove: true}})
	if err != nil {
		// A refused or failed action may not have read (and removed) it.
		removeSandboxTemp(ctx, client, id, token, path)
		return out, err
	}
	return out, json.Unmarshal(raw, &out)
}

// saveSandboxStorageState exports the session's storage state to a
// temporary workspace file, reads it and deletes it.
func saveSandboxStorageState(ctx context.Context, client *api.Client, id string) ([]byte, api.SandboxBrowserStorageStateExported, error) {
	var out api.SandboxBrowserStorageStateExported
	token, err := runningSandboxToken(ctx, client, id)
	if err != nil {
		return nil, out, err
	}
	path := sandboxStorageStateTemp()
	defer removeSandboxTemp(ctx, client, id, token, path)
	raw, err := sandboxActionResult(ctx, client, id, api.SandboxActionRequest{Kind: api.SandboxBrowserActionStorageStateExport,
		StorageState: &api.SandboxBrowserStorageState{Path: path}})
	if err != nil {
		return nil, out, err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, out, err
	}
	data, truncated, err := client.ReadSandboxFile(ctx, id, token, path, int64(api.SandboxBrowserStorageStateMaxBytes))
	if err != nil {
		return nil, out, err
	}
	if truncated {
		return nil, out, fmt.Errorf("the storage state is over %d MiB", api.SandboxBrowserStorageStateMaxBytes>>20)
	}
	return data, out, nil
}

// closeSandboxesQuietly closes sessions, best effort.
func closeSandboxesQuietly(ctx context.Context, client *api.Client, sessions []api.Sandbox) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
	defer cancel()
	for _, s := range sessions {
		_, _ = client.CloseSandbox(ctx, s.ID)
	}
}

func printStorageStateLoaded(id string, out api.SandboxBrowserStorageStateImported) {
	line := fmt.Sprintf("Loaded %d cookies and localStorage of %d origins into %s", out.Cookies, out.Origins, id)
	if out.Skipped > 0 {
		line += fmt.Sprintf(" (%d expired or malformed cookies skipped)", out.Skipped)
	}
	if out.OriginsLeft > 0 {
		line += fmt.Sprintf("; %d origins' localStorage did not fit the action's time and was not loaded", out.OriginsLeft)
	}
	PrintOK(osStdout, "%s", line)
}
