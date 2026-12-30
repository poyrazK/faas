package main

// `gregale job volume` (ADR-20261228093500 §4): the named volumes a job
// reads, and the one it writes.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	jobVolumeUsage     = "usage: gregale job volume <list|set> <job> [args]"
	jobVolumeListUsage = "usage: gregale job volume list <job> [--run RUN_ID]"
	jobVolumeSetUsage  = "usage: gregale job volume set <job> NAME:/path[:ro[@VERSION]|:rw]... | --none"
)

func cmdJobsVolume(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, jobVolumeUsage, "jobs")
		return 1
	}
	switch args[0] {
	case subList:
		return cmdJobsVolumeList(args[1:])
	case "set":
		return cmdJobsVolumeSet(args[1:])
	}
	printCommandValidation(os.Stderr, "unknown jobs volume subcommand %q\n", args[0])
	return unknownSubcommandChoices(os.Stderr, "jobs volume", nestedCliCommand("jobs", "volume"), args[0])
}

func cmdJobsVolumeList(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("job volume list", flag.ContinueOnError)
	run := fs.String("run", "", "the versions this run read and wrote")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 {
		PrintUsage(os.Stderr, jobVolumeListUsage, "jobs")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if *run != "" {
		out, err := client.JobRunVolumes(context.Background(), positional[0], *run)
		if err != nil {
			return printErr("Could not list the run's volumes", err)
		}
		return printJobRunVolumes(out.Volumes)
	}
	out, err := client.JobVolumes(context.Background(), positional[0])
	if err != nil {
		return printErr("Could not list the job's volumes", err)
	}
	return printJobVolumes(out.Volumes, positional[0])
}

func printJobVolumes(vols []api.JobVolume, job string) int {
	if jsonOutput {
		return jsonOut(writeNDJSON(vols))
	}
	if len(vols) == 0 {
		printEmptyResult("volumes", "", "gregale job volume set "+job+" NAME:/path")
		return 0
	}
	for _, v := range vols {
		status := "each run reads the newest version"
		switch {
		case v.Mode == api.SandboxVolumeModeRW:
			status = "each run that succeeds writes a new version"
		case v.Version != "":
			status = "pinned to " + v.Version
		}
		_, _ = fmt.Fprintf(osStdout, "%-32s %-24s %s  %s\n", v.Name, v.MountPath, v.Mode, status)
	}
	return 0
}

func printJobRunVolumes(vols []api.JobRunVolume) int {
	if jsonOutput {
		return jsonOut(writeNDJSON(vols))
	}
	if len(vols) == 0 {
		printEmptyResult("volumes", "", "the job attached none when this run was created")
		return 0
	}
	for _, v := range vols {
		status := "read " + v.Version
		if v.Mode == api.SandboxVolumeModeRW {
			status = "no version written"
			if v.PublishedVersion != "" {
				status = "wrote " + v.PublishedVersion
			}
		}
		_, _ = fmt.Fprintf(osStdout, "%-32s %-24s %s  %s\n", v.Name, v.MountPath, v.Mode, status)
	}
	return 0
}

func cmdJobsVolumeSet(args []string) int {
	flags, positional := splitArgsForFlags(args, "none")
	fs := newFlagSet("job volume set", flag.ContinueOnError)
	none := fs.Bool("none", false, "remove every volume from the job")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) == 0 || *none != (len(positional) == 1) {
		PrintUsage(os.Stderr, jobVolumeSetUsage, "jobs")
		return 1
	}
	vols, err := parseJobVolumes(positional[1:])
	if err != nil {
		return printErr("Invalid volume", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.PutJobVolumes(context.Background(), positional[0], api.PutJobVolumesRequest{Volumes: vols})
	if err != nil {
		return printErr("Could not set the job's volumes", err)
	}
	if !jsonOutput {
		PrintOK(osStdout, "%s attaches %d volume(s) from its next run on", positional[0], len(out.Volumes))
		if len(out.Volumes) == 0 {
			return 0
		}
	}
	return printJobVolumes(out.Volumes, positional[0])
}

// parseJobVolumes reads NAME:/path[:ro[@VERSION]|:rw]. A job reads unless it
// asks to write; a session's --volume is the other way round.
func parseJobVolumes(args []string) ([]api.JobVolumeAttach, error) {
	out := make([]api.JobVolumeAttach, 0, len(args))
	for _, a := range args {
		parts := strings.SplitN(a, ":", 3)
		if len(parts) < 2 || parts[0] == "" || !strings.HasPrefix(parts[1], "/") {
			return nil, fmt.Errorf("%q: want NAME:/path[:ro[@VERSION]|:rw]", a)
		}
		v := api.JobVolumeAttach{Volume: parts[0], MountPath: parts[1], Mode: api.SandboxVolumeModeRO}
		if len(parts) == 3 {
			mode, version, _ := strings.Cut(parts[2], "@")
			switch {
			case mode == api.SandboxVolumeModeRW && version == "":
				v.Mode = api.SandboxVolumeModeRW
			case mode == api.SandboxVolumeModeRO:
				v.Version = version
			default:
				return nil, fmt.Errorf("%q: the mode is ro with an optional @VERSION, or rw", a)
			}
		}
		out = append(out, v)
	}
	if detail := api.JobVolumesProblem(out); detail != "" {
		return nil, errors.New(detail)
	}
	return out, nil
}
