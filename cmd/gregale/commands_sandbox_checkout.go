package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const sandboxCheckoutUsage = "usage: gregale sandbox session repo import <id> <OWNER/REPO> [--ref REF] [--install-id ID] [--idempotency-key KEY]"

func cmdSandboxSessionCheckout(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox session checkout", flag.ContinueOnError)
	ref := fs.String("ref", "", "GitHub branch, tag or commit (default: the repository's default branch)")
	install := fs.Int64("install-id", 0, "GitHub App installation ID when more than one can read the repository")
	key := fs.String("idempotency-key", "", "Reuse this key when retrying the same checkout")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 2 {
		PrintUsage(os.Stderr, sandboxCheckoutUsage, "sandbox-sessions")
		return 1
	}
	if _, err := uuid.Parse(positional[0]); err != nil {
		return printErr("Invalid sandbox session ID", err)
	}
	if *key != "" && !api.ValidSandboxJobKey(*key) {
		return printErr("Invalid checkout idempotency key", api.ErrValidation("use 1 to 128 printable ASCII characters without spaces"))
	}
	if *key == "" {
		*key = uuid.NewString()
	}
	req := api.SandboxCheckoutRequest{Repository: positional[1], Ref: *ref, InstallationID: *install}
	if prob := req.Validate(); prob != nil {
		return printErr("Invalid repository checkout", prob)
	}
	client, err := authedClientWithDeployTimeout(api.SandboxDataTimeout)
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	session, err := client.GetSandbox(ctx, positional[0])
	if err == nil {
		session, err = resumePausedSandbox(ctx, client, session, "")
	}
	if err == nil {
		_, err = sandboxReadyForCommands(ctx, client, session)
	}
	if err != nil {
		return printErr("Could not reach the sandbox session", err)
	}
	receipt, err := client.CheckoutSandbox(api.ContextWithIdempotencyKey(ctx, *key), positional[0], req)
	if err != nil {
		if !jsonOutput {
			PrintWarn(osStderr, "Checkout retry key (pass with --idempotency-key): %s", *key)
		}
		return printErr("Could not check out the repository", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	printSandboxCheckout(receipt)
	return 0
}

func printSandboxCheckout(receipt api.SandboxCheckout) {
	_, _ = fmt.Fprintf(osStderr, "Checked out %s at %s into %s\n", receipt.Repository, receipt.CommitSHA, receipt.Workdir)
}
