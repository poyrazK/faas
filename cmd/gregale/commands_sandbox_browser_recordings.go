package main

// `gregale sandbox browser recordings` (ADR-20261201081510 §5): list, show,
// download and delete browser session recordings. download writes the
// recording, its timeline, its segments and a copy of the replay page,
// which plays the folder offline.

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/browserrecording"
)

const sandboxBrowserRecordingsUsage = "usage: gregale sandbox browser recordings <list|get|download|rm> [args]"

func cmdSandboxBrowserRecordings(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, sandboxBrowserRecordingsUsage, "sandbox-browser")
		return 1
	}
	switch args[0] {
	case subList:
		return cmdSandboxBrowserRecordingList(args[1:])
	case subGet:
		return cmdSandboxBrowserRecordingGet(args[1:])
	case "download":
		return cmdSandboxBrowserRecordingDownload(args[1:])
	case subRm:
		return cmdSandboxBrowserRecordingRm(args[1:])
	}
	PrintUsage(os.Stderr, sandboxBrowserRecordingsUsage, "sandbox-browser")
	return 1
}

func cmdSandboxBrowserRecordingList(args []string) int {
	fs := newFlagSet("sandbox browser recordings list", flag.ContinueOnError)
	before := fs.String("before", "", "list recordings started before this page's next")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || fs.NArg() != 0 {
		PrintUsage(os.Stderr, "usage: gregale sandbox browser recordings list [--before NEXT]", "sandbox-browser")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListBrowserRecordings(context.Background(), *before)
	if err != nil {
		return printErr("Could not list browser recordings", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if len(out.Items) == 0 {
		printEmptyResult("browser recordings", "create a browser session with record: true to record one", "")
		return 0
	}
	for _, r := range out.Items {
		_, _ = fmt.Fprintf(osStdout, "%-36s %-9s %8s %10s  %s\n", r.SandboxID, r.State, formatRecordingDuration(r.DurationMS),
			formatIECBytes(r.Bytes), r.StartedAt.Local().Format(time.DateTime))
	}
	if out.Next != "" {
		_, _ = fmt.Fprintf(os.Stderr, "More: gregale sandbox browser recordings list --before %s\n", out.Next)
	}
	return 0
}

func cmdSandboxBrowserRecordingGet(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, "usage: gregale sandbox browser recordings get <sandbox-id>", "sandbox-browser")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	rec, err := client.SandboxBrowserRecording(context.Background(), args[0])
	if err != nil {
		return printErr("Could not read the recording", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(rec))
	}
	state := rec.State
	if rec.Truncated {
		state += ", size reached"
	}
	_, _ = fmt.Fprintf(osStdout, "Recording of %s (%s)\n", rec.SandboxID, state)
	_, _ = fmt.Fprintf(osStdout, "  %s, %d frames, %s in %d segments\n", formatRecordingDuration(rec.DurationMS), rec.Frames,
		formatIECBytes(rec.Bytes), len(rec.Segments))
	if rec.ExpiresAt != nil {
		_, _ = fmt.Fprintf(osStdout, "  kept until %s\n", rec.ExpiresAt.Local().Format(time.DateOnly))
	}
	_, _ = fmt.Fprintf(osStdout, "  replay: %s%s\n", client.BaseURL(), rec.PlayerURL)
	return 0
}

func cmdSandboxBrowserRecordingDownload(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox browser recordings download", flag.ContinueOnError)
	outDir := fs.String("out", "", "the folder to write (default: recording-<sandbox-id>)")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 {
		PrintUsage(os.Stderr, "usage: gregale sandbox browser recordings download <sandbox-id> [--out DIR]", "sandbox-browser")
		return 1
	}
	id := positional[0]
	dir := *outDir
	if dir == "" {
		dir = "recording-" + id
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	rec, err := client.SandboxBrowserRecording(ctx, id)
	if err != nil {
		return printErr("Could not read the recording", err)
	}
	timeline, err := client.SandboxBrowserRecordingTimeline(ctx, id)
	if err != nil {
		return printErr("Could not read the recording's timeline", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "segments"), 0o700); err != nil {
		return printErr("Could not create the folder", err)
	}
	for name, v := range map[string]any{"recording.json": rec, "timeline.json": timeline} {
		if err := writeRecordingJSON(filepath.Join(dir, name), v); err != nil {
			return printErr("Could not write the recording", err)
		}
	}
	for _, seg := range rec.Segments {
		if err := downloadRecordingSegment(ctx, client, id, seg, dir); err != nil {
			return printErr(fmt.Sprintf("Could not download segment %d", seg.N), err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "player.html"), browserrecording.PlayerHTML(), 0o600); err != nil {
		return printErr("Could not write the replay page", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"dir": dir, "segments": len(rec.Segments), "bytes": rec.Bytes}))
	}
	PrintOK(osStdout, "Wrote %d segments (%s) to %s", len(rec.Segments), formatIECBytes(rec.Bytes), dir)
	_, _ = fmt.Fprintf(osStdout, "Open %s in a browser and choose the folder to replay it.\n", filepath.Join(dir, "player.html"))
	return 0
}

func downloadRecordingSegment(ctx context.Context, client *Client, id string, seg api.SandboxBrowserRecordingSegment, dir string) error {
	path := filepath.Join(dir, "segments", fmt.Sprintf("%06d.tar.gz", seg.N))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := client.DownloadSandboxBrowserRecordingSegment(ctx, id, seg.N, f); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func writeRecordingJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}

func cmdSandboxBrowserRecordingRm(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, "usage: gregale sandbox browser recordings rm <sandbox-id>", "sandbox-browser")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.DeleteSandboxBrowserRecording(context.Background(), args[0]); err != nil {
		return printErr("Could not delete the recording", err)
	}
	if !jsonOutput {
		PrintOK(osStdout, "Deleted the recording of %s", args[0])
	}
	return 0
}

func formatRecordingDuration(ms int64) string {
	return (time.Duration(ms) * time.Millisecond).Round(time.Second).String()
}
