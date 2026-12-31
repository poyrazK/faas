package main

// `gregale sandbox volume file upload <name> <folder> [path]`
// (ADR-20261228093500 §5): a folder into a volume, by way of a short sandbox
// that writes the volume. Files already there are skipped, and the volume
// gets one new version once every change is in.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path"
	"strings"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// sandboxVolumeUploadMount is where the uploading sandbox mounts the volume.
const sandboxVolumeUploadMount = "/volume"

// sandboxVolumeSyncBatchBytes splits an upload into parts. The sandbox keeps
// the chunks of one part on its own disk until the part is in the volume.
const sandboxVolumeSyncBatchBytes = 1 << 30

// sandboxVolumeSync makes a sync write a named volume.
type sandboxVolumeSync struct {
	// MaxBytes is the volume's size.
	MaxBytes int64
	// Delete removes what the local folder does not have.
	Delete bool
}

type sandboxVolumeFolderUpload struct {
	Volume     string `json:"volume"`
	Path       string `json:"path"`
	Written    int    `json:"written"`
	Deleted    int    `json:"deleted"`
	Bytes      int64  `json:"bytes"`
	AlreadyHad int    `json:"already_there"`
	// Kept are the files only the volume has.
	Kept    int    `json:"kept"`
	Version string `json:"version,omitempty"`
}

func uploadSandboxVolumeFolder(name, local, remote string, deleteExtra bool, wait time.Duration) int {
	remote = path.Clean("/" + remote)
	client, err := authedClientWithDeployTimeout(api.SandboxDataTimeout)
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(sandboxSyncContext(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	before, err := client.GetSandboxVolume(ctx, name)
	if err != nil {
		return printErr("Could not read the volume", err)
	}
	_, _ = fmt.Fprintln(osStderr, "Starting a sandbox that writes the volume...")
	d := &sandboxDev{client: client, started: true}
	d.o.create = api.CreateSandboxRequest{Preset: api.SandboxPresetUbuntu, Network: &api.SandboxNetwork{Mode: api.SandboxNetworkNone},
		Volumes: []api.SandboxVolumeAttach{{Volume: name, MountPath: sandboxVolumeUploadMount, Mode: api.SandboxVolumeModeRW}}}
	d.o.defaultPreset = true
	if err := d.create(ctx); err != nil {
		return printErr("Could not start a sandbox", err)
	}
	var report sandboxSyncReport
	code := runSandboxSync(ctx, client, sandboxSyncOptions{ID: d.o.sync.ID, Local: local, Rel: path.Join(sandboxVolumeUploadMount, remote),
		Direction: wsync.DirectionPush, OnConflict: wsync.OnConflictLocal, Quiet: true, Report: &report,
		// --delete asks for them, and the version before the upload has the files.
		AllowDeletes: deleteExtra,
		Volume:       &sandboxVolumeSync{MaxBytes: int64(before.SizeGB) << 30, Delete: deleteExtra}})
	changed := report.Pushed.Written+report.Pushed.Deleted > 0 || len(report.Planned) > 0
	after := before
	if code == 0 && report.Applied && changed {
		after, err = publishSandboxVolumeUpload(ctx, client, name, wait)
	}
	d.closeStarted(ctx)
	if err != nil {
		return printErr("The files are in the volume, but its new version is not stored yet", err)
	}
	if code != 0 || !report.Applied {
		if changed {
			printPartialVolumeUpload(name, before)
		}
		return max(code, 1)
	}
	out := sandboxVolumeFolderUpload{Volume: name, Path: remote, Written: report.Pushed.Written, Deleted: report.Pushed.Deleted,
		Bytes: report.Pushed.Bytes, AlreadyHad: report.InSync, Kept: len(report.LeftRemote)}
	if after.LatestVersion != nil {
		out.Version = after.LatestVersion.ID
	}
	return printSandboxVolumeFolderUpload(out, changed)
}

func publishSandboxVolumeUpload(ctx context.Context, client *Client, name string, wait time.Duration) (api.SandboxVolume, error) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	v, err := client.PublishSandboxVolume(ctx, name)
	if err != nil {
		return v, err
	}
	return waitSandboxVolume(ctx, client, name, v, func(v api.SandboxVolume) bool { return v.VersionRequestedAt != nil })
}

// printPartialVolumeUpload says what an upload that stopped left behind: a
// session stores what it wrote as it closes.
func printPartialVolumeUpload(name string, before api.SandboxVolume) {
	_, _ = fmt.Fprintf(osStderr, "Volume %s may hold part of the folder. Run the same command again to finish; files already there are skipped.\n", name)
	if before.LatestVersion != nil {
		_, _ = fmt.Fprintf(osStderr, "To go back instead: gregale sandbox volume rollback %s --to %s\n", name, before.LatestVersion.ID)
	}
}

func printSandboxVolumeFolderUpload(out sandboxVolumeFolderUpload, changed bool) int {
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if !changed {
		PrintOK(osStdout, "Volume %s already has the folder (%d files)", out.Volume, out.AlreadyHad)
	} else {
		PrintOK(osStdout, "Uploaded %d files (%s) in version %s", out.Written, sandboxSessionBytes(out.Bytes), out.Version)
	}
	var notes []string
	if changed && out.AlreadyHad > 0 {
		notes = append(notes, fmt.Sprintf("%d were already there", out.AlreadyHad))
	}
	if out.Deleted > 0 {
		notes = append(notes, fmt.Sprintf("%d deleted", out.Deleted))
	}
	if out.Kept > 0 {
		notes = append(notes, fmt.Sprintf("%d only the volume has were kept (--delete removes them)", out.Kept))
	}
	if len(notes) > 0 {
		_, _ = fmt.Fprintf(osStdout, "  %s.\n", strings.Join(notes, "; "))
	}
	return 0
}

// splitSandboxVolumePush orders a push so that deletes free their room first,
// and splits what it writes into parts of about max bytes.
func splitSandboxVolumePush(ops []wsync.Op, max int64) [][]wsync.Op {
	var gone, parts = []wsync.Op{}, [][]wsync.Op{}
	var part []wsync.Op
	var size int64
	for _, op := range ops {
		if op.Kind == wsync.OpDelete || op.Kind == wsync.OpRemoveDir {
			gone = append(gone, op)
			continue
		}
		if len(part) > 0 && size+op.Entry.Size > max {
			parts, part, size = append(parts, part), nil, 0
		}
		part, size = append(part, op), size+op.Entry.Size
	}
	if len(part) > 0 {
		parts = append(parts, part)
	}
	if len(gone) > 0 {
		parts = append([][]wsync.Op{gone}, parts...)
	}
	return parts
}

// sendSandboxVolumeSync sends a push to a volume in parts. The answer counts
// what arrived, also when a later part fails.
func sendSandboxVolumeSync(ctx context.Context, client *Client, session api.Sandbox, rel string, root *os.Root,
	ops []wsync.Op, remote wsync.Index) (sandboxSyncSide, error) {
	var out sandboxSyncSide
	parts := splitSandboxVolumePush(ops, sandboxVolumeSyncBatchBytes)
	for i, part := range parts {
		res, chunks, err := sendSandboxSync(ctx, client, session, rel, root, part, remote)
		if err != nil {
			return out, err
		}
		out.Written, out.Deleted, out.Bytes = out.Written+res.Written, out.Deleted+res.Deleted, out.Bytes+res.Bytes
		out.Chunks = chunks
		if len(parts) > 1 {
			_, _ = fmt.Fprintf(osStderr, "Sent part %d of %d.\n", i+1, len(parts))
		}
	}
	return out, nil
}

var errVolumeUploadFolderFlags = errors.New("--delete goes with a folder: it removes the files the folder does not have")

// scanSandboxVolumeFolder reads the folder of a volume upload. All of it is
// data: no ignore file counts, and a file that cannot be read fails the upload
// rather than stay out of the version.
func scanSandboxVolumeFolder(ctx context.Context, root *os.Root, matcher *wsync.Matcher, hashes *wsync.FileCache, maxBytes int64) (wsync.ScanResult, error) {
	hashes.Begin()
	return wsync.Scan(ctx, root, ".", wsync.ScanOptions{Matcher: matcher, Cache: hashes, Dirs: true,
		Limits: wsync.ScanLimits{MaxEntries: api.SandboxArchiveEntriesMax, MaxBytes: maxBytes}})
}
