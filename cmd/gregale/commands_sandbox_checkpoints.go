package main

// `gregale sandbox checkpoint` (ADR-20261209094558 §1): capture a running
// session's memory and disk once, then start any number of sessions from
// it until the checkpoint is deleted.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxCheckpointsUsage      = "usage: gregale sandbox checkpoint <create|list|get|start|rm> [args]"
	sandboxCheckpointCreateUsage = "usage: gregale sandbox checkpoint create <session-id> --name NAME [--label K=V]... [--no-wait] [--wait-timeout D]"
	sandboxCheckpointStartUsage  = "usage: gregale sandbox checkpoint start <name> [--count N] [--name SESSION_NAME] [--kind ephemeral|persistent] [--label K=V]..."
	sandboxCheckpointWaitDefault = 15 * time.Minute
)

func cmdSandboxCheckpoints(args []string) int {
	parent, _ := lookupCliCommand("sandbox-checkpoints")
	if len(args) == 0 {
		PrintUsage(os.Stderr, sandboxCheckpointsUsage, "sandbox-checkpoints")
		return 1
	}
	switch args[0] {
	case subCreate:
		return cmdSandboxCheckpointCreate(args[1:])
	case subList:
		return cmdSandboxCheckpointList(args[1:])
	case subGet:
		return cmdSandboxCheckpointGet(args[1:])
	case "start":
		return cmdSandboxCheckpointStart(args[1:])
	case subRm:
		return cmdSandboxCheckpointRm(args[1:])
	}
	printCommandValidation(os.Stderr, "unknown sandbox checkpoint subcommand %q\n", args[0])
	return unknownSubcommandChoices(os.Stderr, "sandbox-checkpoints", parent, args[0])
}

// cmdSandboxCheckpointCreate checkpoints a running session and, unless
// --no-wait, waits until the checkpoint is ready or failed.
func cmdSandboxCheckpointCreate(args []string) int {
	flags, positional := splitArgsForFlags(args, "no-wait")
	fs := newFlagSet("sandbox checkpoint create", flag.ContinueOnError)
	name := fs.String("name", "", "the checkpoint's name: lowercase letters, digits and hyphens")
	noWait := fs.Bool("no-wait", false, "ask and return without waiting for the checkpoint to be ready")
	waitTimeout := fs.Duration("wait-timeout", sandboxCheckpointWaitDefault, "maximum time to wait")
	var labelArgs multiFlag
	fs.Var(&labelArgs, "label", "label K=V (repeatable)")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || *name == "" {
		PrintUsage(os.Stderr, sandboxCheckpointCreateUsage, "sandbox-checkpoints")
		return 1
	}
	labels, err := sandboxSessionLabels(labelArgs)
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	k, err := client.CreateSandboxCheckpoint(ctx, positional[0], api.CreateSandboxCheckpointRequest{Name: *name, Labels: labels})
	if err != nil {
		return printErr("Could not checkpoint the sandbox session", err)
	}
	if !*noWait {
		if k, err = waitSandboxCheckpoint(ctx, client, k.Name, *waitTimeout); err != nil {
			return printErr("The checkpoint did not become ready", err)
		}
	}
	return printSandboxCheckpoint(k)
}

// sandboxCheckpointPoll is how often a create waits; tests shorten it.
var sandboxCheckpointPoll = 2 * time.Second

// waitSandboxCheckpoint polls a checkpoint until it is no longer saving.
func waitSandboxCheckpoint(ctx context.Context, client *api.Client, ref string, timeout time.Duration) (api.SandboxCheckpoint, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		k, err := client.GetSandboxCheckpoint(ctx, ref)
		if err != nil {
			return k, err
		}
		switch k.State {
		case api.SandboxCheckpointReady:
			return k, nil
		case api.SandboxCheckpointFailed:
			msg := "failed"
			if k.Error != nil {
				msg = k.Error.Code + ": " + k.Error.Message
			}
			return k, errors.New(msg)
		}
		select {
		case <-ctx.Done():
			return k, fmt.Errorf("still %s after %s; read it later with gregale sandbox checkpoint get %s", k.State, timeout, ref)
		case <-time.After(sandboxCheckpointPoll):
		}
	}
}

func cmdSandboxCheckpointList(args []string) int {
	if len(args) != 0 {
		PrintUsage(os.Stderr, "usage: gregale sandbox checkpoint list", "sandbox-checkpoints")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListSandboxCheckpoints(context.Background())
	if err != nil {
		return printErr("Could not list sandbox checkpoints", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.Items))
	}
	if len(out.Items) == 0 {
		printEmptyResult("sandbox checkpoints", "", "gregale sandbox checkpoint create <session-id> --name warm")
		return 0
	}
	for _, k := range out.Items {
		_, _ = fmt.Fprintf(osStdout, "%-32s %-7s %-10s %s\n", k.Name, k.State, sandboxSessionBytes(k.StoredBytes), k.CreatedAt.UTC().Format(time.RFC3339))
	}
	return 0
}

func cmdSandboxCheckpointGet(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, "usage: gregale sandbox checkpoint get <name>", "sandbox-checkpoints")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	k, err := client.GetSandboxCheckpoint(context.Background(), args[0])
	if err != nil {
		return printErr("Could not read the checkpoint", err)
	}
	return printSandboxCheckpoint(k)
}

func printSandboxCheckpoint(k api.SandboxCheckpoint) int {
	if jsonOutput {
		return jsonOut(writeJSON(k))
	}
	_, _ = fmt.Fprintf(osStdout, "name:    %s\nid:      %s\nstate:   %s\nsource:  %s\nshape:   %s %s, %d MB, network %s\nstored:  %s\nready:   %s\n",
		k.Name, k.ID, k.State, k.SourceSandboxID, k.Shape.Kind, k.Shape.Preset, k.Shape.RAMMB, k.Shape.NetworkMode,
		sandboxSessionBytes(k.StoredBytes), sandboxSessionTime(k.ReadyAt))
	if k.Error != nil {
		_, _ = fmt.Fprintf(osStdout, "error:   %s %s\n", k.Error.Code, k.Error.Message)
	}
	return 0
}

// cmdSandboxCheckpointStart starts sessions from a ready checkpoint, all
// or none.
func cmdSandboxCheckpointStart(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox checkpoint start", flag.ContinueOnError)
	count := fs.Int("count", 1, "sessions to start, within the plan's SandboxForkMax")
	name := fs.String("name", "", "name the session among the account's open ones; with --count, NAME-1, NAME-2 and so on")
	kind := fs.String("kind", "", "the sessions' kind: ephemeral (default) or persistent")
	var labelArgs multiFlag
	fs.Var(&labelArgs, "label", "label K=V (repeatable; default: the checkpoint's)")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || *count < 1 {
		PrintUsage(os.Stderr, sandboxCheckpointStartUsage, "sandbox-checkpoints")
		return 1
	}
	if problem := sandboxNamesProblem(*name, *count); problem != "" {
		printCommandValidation(os.Stderr, "%s\n", problem)
		return 1
	}
	labels, err := sandboxSessionLabels(labelArgs)
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.StartSandboxCheckpoint(context.Background(), positional[0], api.StartSandboxCheckpointRequest{Name: *name, Count: *count,
		Kind: *kind, Labels: labels})
	if err != nil {
		return printErr("Could not start sessions from the checkpoint", err)
	}
	for i := range out.Sessions {
		out.Sessions[i].Token, out.Sessions[i].TokenExpiresAt = "", nil
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.Sessions))
	}
	printStartedSandboxes(out.Sessions)
	return 0
}

func cmdSandboxCheckpointRm(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, "usage: gregale sandbox checkpoint delete <name>", "sandbox-checkpoints")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.DeleteSandboxCheckpoint(context.Background(), args[0]); err != nil {
		return printErr("Could not delete the checkpoint", err)
	}
	if !jsonOutput {
		PrintOK(osStdout, "Deleted sandbox checkpoint %s; sessions started from it keep running", args[0])
	}
	return 0
}
