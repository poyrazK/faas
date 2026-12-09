package main

// `gregale sandbox volume` (ADR-20261209094558 §2): named volumes an
// account keeps apart from any session. A session attaches them at create
// (`gregale sandbox session create --volume NAME:/path[:ro]`): one session
// writes a volume at a time, any number read a stored version of it.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxVolumesUsage       = "usage: gregale sandbox volume <create|list|get|versions|publish|resize|rm> [args]"
	sandboxVolumePublishUsage = "usage: gregale sandbox volume publish <name> [--no-wait] [--wait-timeout D]"
	sandboxVolumeCreateUsage  = "usage: gregale sandbox volume create <name> --size-gb N [--label K=V]..."
	sandboxVolumeGrowUsage    = "usage: gregale sandbox volume resize <name> --size-gb N"
)

func cmdSandboxVolumes(args []string) int {
	parent, _ := lookupCliCommand("sandbox-volumes")
	if len(args) == 0 {
		PrintUsage(os.Stderr, sandboxVolumesUsage, "sandbox-volumes")
		return 1
	}
	switch args[0] {
	case subCreate:
		return cmdSandboxVolumeCreate(args[1:])
	case subList:
		return cmdSandboxVolumeList(args[1:])
	case subGet:
		return cmdSandboxVolumeGet(args[1:])
	case "versions":
		return cmdSandboxVolumeVersions(args[1:])
	case "resize":
		return cmdSandboxVolumeGrow(args[1:])
	case "publish":
		return cmdSandboxVolumePublish(args[1:])
	case subRm:
		return cmdSandboxVolumeRm(args[1:])
	}
	printCommandValidation(os.Stderr, "unknown sandbox volume subcommand %q\n", args[0])
	return unknownSubcommandChoices(os.Stderr, "sandbox-volumes", parent, args[0])
}

func cmdSandboxVolumeCreate(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox volume create", flag.ContinueOnError)
	sizeGB := fs.Int("size-gb", 0, "the volume's size in GB, within the plan's SandboxVolumeMaxGB")
	var labelArgs multiFlag
	fs.Var(&labelArgs, "label", "label K=V (repeatable)")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || *sizeGB < 1 {
		PrintUsage(os.Stderr, sandboxVolumeCreateUsage, "sandbox-volumes")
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
	v, err := client.CreateSandboxVolume(context.Background(), api.CreateSandboxVolumeRequest{Name: positional[0], SizeGB: *sizeGB, Labels: labels})
	if err != nil {
		return printErr("Could not create the sandbox volume", err)
	}
	return printSandboxVolume(v)
}

func cmdSandboxVolumeList(args []string) int {
	if len(args) != 0 {
		PrintUsage(os.Stderr, "usage: gregale sandbox volume list", "sandbox-volumes")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListSandboxVolumes(context.Background())
	if err != nil {
		return printErr("Could not list sandbox volumes", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.Items))
	}
	if len(out.Items) == 0 {
		printEmptyResult("sandbox volumes", "", "gregale sandbox volume create data --size-gb 10")
		return 0
	}
	for _, v := range out.Items {
		writer := "-"
		if v.WriterSandboxID != "" {
			writer = v.WriterSandboxID
		}
		_, _ = fmt.Fprintf(osStdout, "%-32s %4d GB  %-10s %s\n", v.Name, v.SizeGB, sandboxSessionBytes(v.StoredBytes), writer)
	}
	return 0
}

func cmdSandboxVolumeGet(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, "usage: gregale sandbox volume get <name>", "sandbox-volumes")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	v, err := client.GetSandboxVolume(context.Background(), args[0])
	if err != nil {
		return printErr("Could not read the sandbox volume", err)
	}
	return printSandboxVolume(v)
}

func printSandboxVolume(v api.SandboxVolume) int {
	if jsonOutput {
		return jsonOut(writeJSON(v))
	}
	writer := "-"
	if v.WriterSandboxID != "" {
		writer = v.WriterSandboxID
	}
	latest := "-"
	if v.LatestVersion != nil {
		latest = v.LatestVersion.ID + " (" + sandboxSessionTime(v.LatestVersion.StoredAt) + ")"
	}
	_, _ = fmt.Fprintf(osStdout, "name:    %s\nid:      %s\nsize:    %d GB\nwriter:  %s\nlatest:  %s\nstored:  %s\n",
		v.Name, v.ID, v.SizeGB, writer, latest, sandboxSessionBytes(v.StoredBytes))
	return 0
}

func cmdSandboxVolumeVersions(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, "usage: gregale sandbox volume versions <name>", "sandbox-volumes")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListSandboxVolumeVersions(context.Background(), args[0])
	if err != nil {
		return printErr("Could not list the volume's versions", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.Items))
	}
	if len(out.Items) == 0 {
		printEmptyResult("versions", "", "a session writing the volume stores one as it runs and as it closes")
		return 0
	}
	for _, x := range out.Items {
		_, _ = fmt.Fprintf(osStdout, "%s  %-8s %-8s %s\n", x.ID, x.State, x.Reason, x.CreatedAt.UTC().Format(time.RFC3339))
	}
	return 0
}

func cmdSandboxVolumeGrow(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox volume resize", flag.ContinueOnError)
	sizeGB := fs.Int("size-gb", 0, "the new size in GB; a volume never shrinks")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || *sizeGB < 1 {
		PrintUsage(os.Stderr, sandboxVolumeGrowUsage, "sandbox-volumes")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	v, err := client.GrowSandboxVolume(context.Background(), positional[0], *sizeGB)
	if err != nil {
		return printErr("Could not grow the sandbox volume", err)
	}
	return printSandboxVolume(v)
}

// sandboxVolumePoll is how often publish waits; tests shorten it.
var sandboxVolumePoll = 2 * time.Second

// cmdSandboxVolumePublish asks the volume's writer for a version now and,
// unless --no-wait, waits until it is stored, so readers can start on it.
func cmdSandboxVolumePublish(args []string) int {
	flags, positional := splitArgsForFlags(args, "no-wait")
	fs := newFlagSet("sandbox volume publish", flag.ContinueOnError)
	noWait := fs.Bool("no-wait", false, "ask and return without waiting for the version")
	waitTimeout := fs.Duration("wait-timeout", 5*time.Minute, "maximum time to wait")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 {
		PrintUsage(os.Stderr, sandboxVolumePublishUsage, "sandbox-volumes")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), *waitTimeout)
	defer cancel()
	v, err := client.PublishSandboxVolume(ctx, positional[0])
	if err != nil {
		return printErr("Could not publish the sandbox volume", err)
	}
	for !*noWait && v.VersionRequestedAt != nil {
		select {
		case <-ctx.Done():
			return printErr("The version is not stored yet", fmt.Errorf("still taking it after %s; read it later with gregale sandbox volume get %s", *waitTimeout, positional[0]))
		case <-time.After(sandboxVolumePoll):
		}
		if v, err = client.GetSandboxVolume(ctx, positional[0]); err != nil {
			return printErr("Could not read the sandbox volume", err)
		}
	}
	return printSandboxVolume(v)
}

func cmdSandboxVolumeRm(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, "usage: gregale sandbox volume delete <name>", "sandbox-volumes")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.DeleteSandboxVolume(context.Background(), args[0]); err != nil {
		return printErr("Could not delete the sandbox volume", err)
	}
	if !jsonOutput {
		PrintOK(osStdout, "Deleted sandbox volume %s", args[0])
	}
	return 0
}

// parseSandboxVolumeFlags reads --volume NAME:/path[:rw|:ro[@VERSION]].
func parseSandboxVolumeFlags(args []string) ([]api.SandboxVolumeAttach, error) {
	out := make([]api.SandboxVolumeAttach, 0, len(args))
	for _, a := range args {
		parts := strings.SplitN(a, ":", 3)
		if len(parts) < 2 || parts[0] == "" || !strings.HasPrefix(parts[1], "/") {
			return nil, fmt.Errorf("--volume %q: want NAME:/path[:rw|:ro[@VERSION]]", a)
		}
		v := api.SandboxVolumeAttach{Volume: parts[0], MountPath: parts[1], Mode: api.SandboxVolumeModeRW}
		if len(parts) == 3 {
			mode, version, _ := strings.Cut(parts[2], "@")
			switch {
			case mode == api.SandboxVolumeModeRW && version == "":
			case mode == api.SandboxVolumeModeRO:
				v.Mode, v.Version = api.SandboxVolumeModeRO, version
			default:
				return nil, fmt.Errorf("--volume %q: the mode is rw, or ro with an optional @VERSION", a)
			}
		}
		out = append(out, v)
	}
	return out, nil
}
