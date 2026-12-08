package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdSandboxJobSecret(args []string) int {
	const usage = "usage: gregale sandbox job secret set PROJECT/ENVIRONMENT/KEY --from-stdin | revoke PROJECT/ENVIRONMENT/KEY"
	if len(args) == 0 || sandboxJobHelp(args) {
		PrintUsage(os.Stdout, usage, "sandbox-jobs")
		return 0
	}
	set := args[0] == "set"
	if (set && (len(args) != 3 || args[2] != "--from-stdin")) || (!set && (args[0] != "revoke" || len(args) != 2)) {
		PrintUsage(os.Stderr, usage, "sandbox-jobs")
		return 1
	}
	path, problem := api.ParseSandboxJobSecretPath(args[1])
	if problem != nil {
		return printErr("Invalid sandbox job secret reference", problem)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	if !set {
		if err := client.RevokeSandboxJobSecret(ctx, path); err != nil {
			return printErr("Could not revoke sandbox job secret", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(map[string]string{"reference": path.String(), "status": "revoked"}))
		}
		_, _ = fmt.Fprintf(osStdout, "Revoked %s\n", path.String())
		return 0
	}
	value, err := readLimitedStdin(api.SandboxJobSecretMaxBytes + 2)
	if err != nil {
		return printErr("Could not read sandbox job secret", err)
	}
	defer clear(value)
	if withoutCRLF, found := bytes.CutSuffix(value, []byte("\r\n")); found {
		value = withoutCRLF
	} else {
		value = bytes.TrimSuffix(value, []byte("\n"))
	}
	if len(value) == 0 || len(value) > api.SandboxJobSecretMaxBytes || bytes.IndexByte(value, 0) >= 0 || !utf8.Valid(value) {
		return printErr("Invalid sandbox job secret", errors.New("stdin must contain 1 to 4096 bytes of UTF-8 without a NUL byte"))
	}
	secret, err := client.PutSandboxJobSecret(ctx, path, string(value))
	if err != nil {
		return printErr("Could not set sandbox job secret", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(secret))
	}
	_, _ = fmt.Fprintf(osStdout, "Stored %s (version %d)\n", secret.Reference, secret.Version)
	return 0
}
