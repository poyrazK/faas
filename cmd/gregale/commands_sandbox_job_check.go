package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
)

func checkSandboxJob(ctx context.Context, client *Client, directory string, request api.CreateSandboxJobRequest) int {
	req := api.SandboxJobCheckRequest{CreateSandboxJobRequest: request}
	if directory != "" {
		sum := sha256.New()
		size, unpackedBytes, err := writeSandboxJobSource(ctx, sum, directory)
		if err != nil {
			return printErr("Could not prepare the local sandbox source", err)
		}
		req.LocalSourceBytes = size
		req.LocalSourceUnpackedBytes = &unpackedBytes
		req.LocalSourceSHA256 = hex.EncodeToString(sum.Sum(nil))
	}
	result, err := client.CheckSandboxJob(ctx, req)
	if err != nil {
		return printErr("Sandbox job check failed", err)
	}
	return printSandboxJobCheck(result, directory)
}

func printSandboxJobCheck(result api.SandboxJobCheck, directory string) int {
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	_, _ = fmt.Fprintln(osStdout, "Sandbox job check passed")
	switch result.Source.Kind {
	case api.SandboxJobSourceLocal:
		_, _ = fmt.Fprintf(osStdout, "Local source %s (%d compressed bytes)\n", directory, result.Source.Bytes)
		if !result.Source.QuotaChecked {
			_, _ = fmt.Fprintln(osStdout, "Remaining snapshot quota was not checked.")
		}
	case api.SandboxJobSourceSnapshot:
		_, _ = fmt.Fprintf(osStdout, "Source snapshot %s (%d bytes)\n", result.Source.SnapshotID, result.Source.Bytes)
	case api.SandboxJobSourceRepository:
		_, _ = fmt.Fprintf(osStdout, "Repository %s (%s)\n", result.Source.Repository, result.Source.Ref)
	}
	if result.Template != "" {
		_, _ = fmt.Fprintf(osStdout, "Template %s (build %s)\n", result.Template, result.TemplateBuildID)
	} else {
		_, _ = fmt.Fprintf(osStdout, "Preset %s\n", result.Preset)
	}
	_, _ = fmt.Fprintf(osStdout, "Memory %d MiB\nTimeout %ds (plan limit %ds)\n", result.RAMMB, result.TimeoutSeconds, result.MaxTimeoutSeconds)
	printSandboxJobNetwork(result.Network)
	for _, ref := range result.Secrets {
		_, _ = fmt.Fprintf(osStdout, "Secret %s from %s\n", ref.Env, ref.Reference)
	}
	return 0
}
