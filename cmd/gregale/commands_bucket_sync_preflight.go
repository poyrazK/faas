package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/signal"
	"path"
	"slices"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
)

const bucketSyncPreflightTimeout = bucketDownloadSigningRetryBudget + 30*time.Second

type bucketSyncPreflightReport struct {
	PlanSHA256     string                             `json:"plan_sha256"`
	App            string                             `json:"app"`
	Bucket         string                             `json:"bucket_id"`
	AsOf           time.Time                          `json:"as_of,omitzero"`
	Ready          bool                               `json:"ready"`
	Entries        []bucketSyncPreflightEntry         `json:"entries"`
	Filesystems    []bucketSyncFilesystemReport       `json:"filesystems,omitempty"`
	ReadCapability *bucketSyncPreflightReadCapability `json:"read_capability,omitempty"`
}

type bucketSyncPreflightReadCapability struct {
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

type bucketSyncPreflightEntry struct {
	Key        string                  `json:"key"`
	Path       string                  `json:"path"`
	Status     string                  `json:"status"`
	Expected   bucketSyncRemoteObject  `json:"expected"`
	Observed   *bucketSyncRemoteObject `json:"observed,omitempty"`
	Detail     string                  `json:"detail,omitempty"`
	Filesystem string                  `json:"filesystem,omitempty"`

	plannerFailure string
}

type bucketSyncPreflightClient interface {
	bucketTransferClient
	BatchBucketObjectSyncHead(context.Context, string, string, api.ObjectSyncHeadBatchRequest) (api.ObjectSyncHeadBatch, error)
}

type bucketSyncPreflightOptions struct {
	checkpointDir    string
	checkDestination bool
	publishOnly      bool
	spaceProbe       bucketSyncPreflightSpaceProbe
	poolProbe        bucketSyncPoolSpaceProbe
	minFreeBytes     uint64
}

func cmdBucketSyncPreflight(args []string) int {
	if len(args) == 0 || args[0] == "" {
		PrintUsage(osStderr, bucketSyncUsage, "bucket")
		return 1
	}
	flags := newFlagSet("bucket sync preflight", flag.ContinueOnError)
	setFlagOutput(flags, osStderr)
	resume := flags.Bool("resume", false, "verify completed files before checking pending downloads")
	publishOnly := flags.Bool("publish-only", false, "preview offline publication of verified staged downloads")
	checkDestination := flags.Bool("check-destination", false, "check pending restore paths for local conflicts")
	checkSpace := flags.Bool("check-space", false, "check destination paths and estimate available filesystem space")
	minFree := flags.String("min-free-bytes", "", "check that this much filesystem space remains after restores")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		PrintUsage(osStderr, bucketSyncUsage, "bucket")
		return 1
	}
	plan, digest, err := readSavedBucketSyncPlan(args[0])
	if err != nil {
		return printErr("Could not read bucket sync plan", err)
	}
	if plan.Direction != "pull" {
		return printErr("Could not check bucket sync plan", errors.New("preflight requires a saved pull plan"))
	}
	if *publishOnly && !*resume {
		return printErr("Could not check bucket sync plan", errors.New("--publish-only requires --resume"))
	}
	options := bucketSyncPreflightOptions{checkDestination: *checkDestination, publishOnly: *publishOnly}
	if flagWasSet(flags, "min-free-bytes") {
		bytes, err := parseBucketSyncByteCount(*minFree)
		if err != nil {
			return printErr("Could not check bucket sync plan", fmt.Errorf("--min-free-bytes %w", err))
		}
		options.minFreeBytes = uint64(bytes)
	}
	if *checkSpace || options.minFreeBytes != 0 {
		options.spaceProbe = probeBucketSyncFilesystem
	}
	if *resume {
		options.checkpointDir, err = findBucketSyncCheckpoint(digest)
		if err != nil {
			return printErr("Could not read bucket sync checkpoint", err)
		}
		if options.checkpointDir == "" {
			return printErr("Could not check bucket sync plan", errors.New("no checkpoint for this saved plan in the current Gregale state directory"))
		}
	}
	var client bucketSyncPreflightClient
	if !options.publishOnly {
		configured, err := authedClient()
		if err != nil {
			return printErr("Not logged in", err)
		}
		if endpoint, err := validateConfigAPIBase(configured.BaseURL()); err != nil || endpoint != plan.APIBase {
			return printErr("Could not check bucket sync plan", errors.New("saved plan belongs to a different API endpoint"))
		}
		client = configured
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	report, err := preflightBucketSync(ctx, client, plan, options)
	if err != nil {
		return printErr("Could not check bucket sync plan", err)
	}
	report.PlanSHA256 = digest
	if jsonOutput {
		if code := jsonOut(writeJSON(report)); code != 0 {
			return code
		}
	} else if err := renderBucketSyncPreflight(osStdout, report); err != nil {
		return printErr("Could not write bucket sync preflight", err)
	}
	if !report.Ready {
		return 1
	}
	return 0
}

func preflightBucketSync(ctx context.Context, client bucketSyncPreflightClient, plan bucketSyncPlan, options bucketSyncPreflightOptions) (bucketSyncPreflightReport, error) {
	var root, ancestor *os.Root
	var rootInfo fs.FileInfo
	var rootCreationBlocked bool
	checkSpace := options.spaceProbe != nil && !options.publishOnly
	checkDestination := options.checkDestination || options.publishOnly || checkSpace
	if options.checkpointDir != "" || checkDestination {
		var err error
		ancestor, err = openBucketSyncPullAncestor(plan.Directory)
		if err != nil {
			return bucketSyncPreflightReport{}, err
		}
		defer closeBucketResource(ancestor)
		rootInfo, err = ancestor.Stat(".")
		if err != nil {
			return bucketSyncPreflightReport{}, err
		}
		if ancestor.Name() == plan.Directory {
			root = ancestor
		} else if checkDestination && !options.publishOnly {
			rootCreationBlocked = bucketSyncCreateDirectoryBlocked(ancestor)
		}
	}
	report := bucketSyncPreflightReport{
		App: plan.App, Bucket: plan.Bucket, AsOf: plan.AsOf, Ready: true, Entries: []bucketSyncPreflightEntry{},
	}
	space := bucketSyncSpaceCheck{
		probe: options.spaceProbe, poolProbe: options.poolProbe, floor: options.minFreeBytes,
		index: make(map[bucketSyncFilesystemKey]int), credited: make(map[[2]uint64]bool),
	}
	for i, entry := range plan.Entries {
		if err := ctx.Err(); err != nil {
			return bucketSyncPreflightReport{}, err
		}
		if entry.Action != "would_download" {
			continue
		}
		row := bucketSyncPreflightEntry{Key: entry.Key, Path: entry.Path, Expected: *entry.Remote}
		var saved bucketSyncEntryCheckpoint
		if options.checkpointDir != "" {
			saved = checkBucketSyncResumeEntry(ctx, root, bucketSyncEntryCheckpointPath(options.checkpointDir, i), entry, &row)
		}
		if !options.publishOnly && root != nil && saved.PullReplacement != "" {
			// Resume cleans these stages before scheduling, including for
			// downloads that preflight rules out because of a local conflict.
			checkBucketSyncResumeReplacement(root, path.Dir(entry.Path), saved.PullReplacement, &space, &row)
		}
		if row.Status == "" && rootCreationBlocked {
			row.Status, row.Detail = "local_conflict", "parent directory does not permit creating the restore directory"
		}
		if row.Status == "" && (checkDestination || saved.PullSHA256 != "") {
			parent, parentExists, discardsStage := checkBucketSyncDestination(ctx, root, entry, saved, options.publishOnly, &row)
			if checkSpace && discardsStage && saved.PullStage != "" && saved.PullSHA256 == "" {
				// The worker can discard an unverified stage even when
				// it cannot restore the object at this destination.
				space.addCleanup(parent, estimateBucketSyncReclaimableStage(parent, saved.PullStage), false)
			}
			if checkSpace && row.Status == "" {
				var stage bucketSyncPreflightStage
				if parentExists && saved.PullParts != nil {
					stage = checkBucketSyncStagedParts(ctx, client, plan, entry, parent, saved, &row)
				} else if parentExists && saved.PullStage != "" && saved.PullSHA256 == "" {
					stage.reclaim = estimateBucketSyncReclaimableStage(parent, saved.PullStage)
				}
				probeRoot := parent
				if root == nil {
					probeRoot = ancestor
				}
				if row.Status == "" {
					space.add(probeRoot, bucketSyncSpaceEntry{
						index:             len(report.Entries),
						required:          uint64(row.Expected.SizeBytes - stage.verifiedBytes),
						mayPublishInPlace: stage.mayPublishInPlace,
					}, stage.reclaim)
				} else if stage.reclaim.bytes != 0 {
					// An apply worker discards a stage rejected by the
					// planner even though the object cannot be restored.
					space.addCleanup(probeRoot, stage.reclaim, false)
				}
			}
			if parent != nil {
				_ = parent.Close()
			}
		}
		report.Entries = append(report.Entries, row)
	}
	space.finish(ctx, &report)
	if rootInfo != nil {
		current, err := os.Lstat(ancestor.Name())
		if err != nil || !current.IsDir() || !os.SameFile(rootInfo, current) {
			return bucketSyncPreflightReport{}, errors.New("restore directory changed during preflight")
		}
	}
	var pending []*bucketSyncPreflightEntry
	for i := range report.Entries {
		row := &report.Entries[i]
		if row.Status != "" {
			continue
		}
		if options.publishOnly {
			row.Status, row.Detail = "deferred", "restore still needs a download"
			continue
		}
		row.Status = "unverified"
		pending = append(pending, row)
	}

	useSignedHead := false
	for entries := range slices.Chunk(pending, api.MaxObjectSyncHeadBatch) {
		if err := ctx.Err(); err != nil {
			return bucketSyncPreflightReport{}, err
		}
		if !useSignedHead {
			useSignedHead = checkBucketSyncBatch(ctx, client, plan, entries)
		}
		if useSignedHead {
			for _, row := range entries {
				if err := ctx.Err(); err != nil {
					return bucketSyncPreflightReport{}, err
				}
				checkBucketSyncRemote(ctx, client, plan, row)
			}
		}
	}
	for _, row := range pending {
		if row.Status == "ready" && row.plannerFailure != "" {
			row.Status, row.Detail = "unverified", row.plannerFailure
		}
	}
	if !options.publishOnly {
		report.ReadCapability = checkBucketSyncReadCapability(ctx, client, plan, report.Entries)
	}
	for i := range report.Entries {
		status := report.Entries[i].Status
		report.Ready = report.Ready && (status == "ready" || status == "already_restored")
	}
	return report, ctx.Err()
}

func checkBucketSyncResumeEntry(ctx context.Context, root *os.Root, checkpoint string, entry bucketSyncEntry, row *bucketSyncPreflightEntry) bucketSyncEntryCheckpoint {
	saved, err := loadBucketSyncEntryCheckpoint(checkpoint, entry)
	if err != nil {
		row.Status, row.Detail = "checkpoint_unreadable", redactErrorText(err.Error())
		return bucketSyncEntryCheckpoint{}
	}
	switch saved.Result.Status {
	case "conflict":
		row.Status, row.Detail = "conflict", "restore checkpoint records a conflict"
		if saved.Result.Detail != "" {
			row.Detail = redactErrorText(saved.Result.Detail)
		}
	case "completed":
		err := verifyBucketSyncRestoredFile(ctx, root, bucketSyncLocalFile{
			Path: entry.Path, SizeBytes: entry.Remote.SizeBytes, SHA256: saved.PullSHA256,
		})
		switch {
		case err == nil:
			row.Status, row.Detail = "already_restored", "local file matches its restore checkpoint"
		case errors.Is(err, fs.ErrNotExist):
			row.Status, row.Detail = "local_missing", "restored file is missing"
		case errors.Is(err, errBucketSyncSourceChanged), errors.Is(err, errBucketSyncPullDestination):
			row.Status, row.Detail = "local_changed", "file differs from its restore checkpoint"
		default:
			row.Status, row.Detail = "local_unreadable", redactErrorText(err.Error())
		}
	}
	return saved
}

func checkBucketSyncResumeReplacement(root *os.Root, relativeParent, name string, space *bucketSyncSpaceCheck, row *bucketSyncPreflightEntry) {
	parent, err := openBucketSyncPullDirectory(root, relativeParent, false)
	if err == nil {
		defer closeBucketResource(parent)
		var info os.FileInfo
		info, err = inspectBucketSyncPullReplacement(parent, name)
		if err == nil && space.probe != nil {
			space.addCleanup(parent, estimateUnchangedBucketSyncStage(parent, name, info), true)
		}
	}
	switch {
	case err == nil || errors.Is(err, fs.ErrNotExist):
		return
	case errors.Is(err, errBucketSyncPullDestination):
		row.Status, row.Detail = "local_conflict", "interrupted restore replacement cannot be safely removed"
	default:
		row.Status, row.Detail = "local_unreadable", redactErrorText(err.Error())
	}
}

// Return the closest existing parent, whether it is the direct parent, and
// whether apply would discard an unverified stage despite a destination
// conflict. The caller closes the parent after inspection.
func checkBucketSyncDestination(ctx context.Context, root *os.Root, entry bucketSyncEntry, saved bucketSyncEntryCheckpoint, publishOnly bool, row *bucketSyncPreflightEntry) (parent *os.Root, parentExists, discardsStage bool) {
	if root == nil {
		return nil, false, false
	}
	parent, err := walkBucketSyncPullDirectory(root, path.Dir(entry.Path), false)
	switch {
	case errors.Is(err, fs.ErrNotExist) && parent != nil:
		if !publishOnly && bucketSyncCreateDirectoryBlocked(parent) {
			row.Status, row.Detail = "local_conflict", "parent directory does not permit creating the restore directory"
		}
		return parent, false, false
	case errors.Is(err, errBucketSyncPullDestination):
		row.Status, row.Detail = "local_conflict", redactErrorText(err.Error())
		return nil, false, false
	case err != nil:
		row.Status, row.Detail = "local_unreadable", redactErrorText(err.Error())
		return nil, false, false
	}

	name := path.Base(entry.Path)
	info, err := parent.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if saved.PullSHA256 != "" {
			checkBucketSyncPublishReady(ctx, root, parent, entry, saved, row)
		} else if saved.PullStage != "" {
			stage, stageErr := inspectBucketSyncPullStage(parent, saved.PullStage)
			switch {
			case errors.Is(stageErr, errBucketSyncPullDestination):
				row.Status, row.Detail = "local_conflict", "restore stage is not a private regular file"
			case stageErr != nil && !errors.Is(stageErr, fs.ErrNotExist):
				row.Status, row.Detail = "local_unreadable", redactErrorText(stageErr.Error())
			case stageErr == nil && saved.PullParts != nil && checkBucketDownloadLinkCount(stage) != nil:
				row.Status, row.Detail = "local_conflict", "multipart restore stage has another hard link"
			case stageErr == nil && !publishOnly && saved.PullParts == nil:
				if detail := bucketSyncStageRemovalBlocker(parent, saved.PullStage, stage); detail != "" {
					row.Status, row.Detail = "local_conflict", detail
				}
			}
		}
		if row.Status == "" && !publishOnly && bucketSyncCreateFileBlocked(parent) {
			row.Status, row.Detail = "local_conflict", "restore directory does not permit creating files"
			// Apply discards an obsolete single-stream stage before it tries
			// to create a new one. Retained parts can still be useful.
			return parent, true, saved.PullParts == nil
		}
		return parent, true, false
	case err != nil:
		_ = parent.Close()
		row.Status, row.Detail = "local_unreadable", redactErrorText(err.Error())
		return nil, false, false
	}
	// A completed link can survive an interruption before its checkpoint
	// update. Apply recognizes that link through the verified staging file.
	if saved.PullSHA256 != "" && info.Mode().Perm()&0077 == 0 && publishedBucketSyncStage(parent, saved.PullStage, name) {
		local := bucketSyncLocalFile{Path: name, SizeBytes: entry.Remote.SizeBytes, SHA256: saved.PullSHA256}
		if verifyBucketSyncRestoredFile(ctx, parent, local) == nil && publishedBucketSyncStage(parent, saved.PullStage, name) {
			row.Status, row.Detail = "already_restored", "published file matches its staging checkpoint"
			_ = parent.Close()
			return nil, false, false
		}
	}
	row.Status, row.Detail = "local_conflict", "restore destination is occupied"
	return parent, true, true
}

func checkBucketSyncPublishReady(ctx context.Context, root, parent *os.Root, entry bucketSyncEntry, saved bucketSyncEntryCheckpoint, row *bucketSyncPreflightEntry) {
	before, err := parent.Lstat(saved.PullStage)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// Apply can download the pinned revision again if the stage is gone.
		return
	case err != nil:
		row.Status, row.Detail = "local_unreadable", redactErrorText(err.Error())
		return
	case !before.Mode().IsRegular() || before.Mode().Perm()&0077 != 0:
		row.Status, row.Detail = "local_conflict", "restore stage is not a private regular file"
		return
	}
	local := bucketSyncLocalFile{Path: saved.PullStage, SizeBytes: entry.Remote.SizeBytes, SHA256: saved.PullSHA256}
	err = verifyBucketSyncRestoredFile(ctx, parent, local)
	switch {
	case errors.Is(err, errBucketSyncSourceChanged), errors.Is(err, errBucketSyncPullDestination), errors.Is(err, fs.ErrNotExist):
		row.Status, row.Detail = "local_conflict", "restore stage differs from its verified checkpoint"
		return
	case err != nil:
		row.Status, row.Detail = "local_unreadable", redactErrorText(err.Error())
		return
	}
	current, err := openBucketSyncPullDirectory(root, path.Dir(entry.Path), false)
	if err != nil {
		row.Status, row.Detail = "local_conflict", "restore stage path changed during preflight"
		return
	}
	defer closeBucketResource(current)
	after, err := current.Lstat(saved.PullStage)
	if err != nil || !os.SameFile(before, after) || before.Mode() != after.Mode() ||
		before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		row.Status, row.Detail = "local_conflict", "restore stage changed during preflight"
		return
	}
	if _, err := current.Lstat(path.Base(entry.Path)); !errors.Is(err, fs.ErrNotExist) {
		row.Status, row.Detail = "local_conflict", "restore destination changed during preflight"
		return
	}
	if detail := bucketSyncStagePublicationBlocker(current, saved.PullStage, after); detail != "" {
		row.Status, row.Detail = "local_conflict", detail
		return
	}
	row.Status, row.Detail = "ready", "verified stage is ready to publish"
}

type bucketSyncPreflightStage struct {
	verifiedBytes     int64
	reclaim           bucketSyncReclaimableStage
	mayPublishInPlace bool
}

func estimateUnchangedBucketSyncStage(parent *os.Root, name string, before os.FileInfo) bucketSyncReclaimableStage {
	reclaim := estimateBucketSyncReclaimableStage(parent, name)
	if !sameBucketSyncStage(before, reclaim.info) {
		return bucketSyncReclaimableStage{}
	}
	return reclaim
}

func checkBucketSyncStagedParts(ctx context.Context, client bucketTransferClient, plan bucketSyncPlan, entry bucketSyncEntry, parent *os.Root, saved bucketSyncEntryCheckpoint, row *bucketSyncPreflightEntry) bucketSyncPreflightStage {
	var noProgress bucketSyncPreflightStage
	before, err := parent.Lstat(saved.PullStage)
	if errors.Is(err, fs.ErrNotExist) {
		return noProgress
	}
	if err != nil {
		row.Status, row.Detail = "local_unreadable", redactErrorText(err.Error())
		return noProgress
	}
	if !before.Mode().IsRegular() || before.Mode().Perm()&0077 != 0 || checkBucketDownloadLinkCount(before) != nil {
		row.Status, row.Detail = "local_conflict", "restore stage is not a private regular file"
		return noProgress
	}
	hasProgress := slices.Contains(saved.PullParts.Completed, 1) || len(saved.PullParts.Prefixes) != 0
	metadataCtx, cancel := context.WithTimeout(ctx, bucketSyncPreflightTimeout)
	var progress bucketSyncFileProgress
	download, layout, err := planBucketSyncPullParts(metadataCtx, client, bucketTransferOptions{
		app: plan.App, bucket: plan.Bucket, key: entry.Key, versionID: entry.Remote.VersionID,
	}, entry, &progress)
	cancel()
	switch {
	case errors.Is(err, errBucketSyncPullRemote):
		row.Status, row.Detail = "changed", errBucketSyncPullRemote.Error()
		return bucketSyncPreflightStage{reclaim: estimateUnchangedBucketSyncStage(parent, saved.PullStage, before)}
	case err != nil:
		// A planner failure is distinct from whole-object fallback.
		// Keep the full space estimate and allow the remote check to
		// report a missing or changed object.
		row.plannerFailure = "could not verify multipart download plan: " + redactErrorText(err.Error())
		return noProgress
	case layout == "" && slices.Contains(saved.PullParts.Completed, 0):
		// Whole-object fallback discards an incomplete stage before
		// reserving the full size.
		if detail := bucketSyncStageRemovalBlocker(parent, saved.PullStage, before); detail != "" {
			row.Status, row.Detail = "local_conflict", detail
			return noProgress
		}
		return bucketSyncPreflightStage{reclaim: estimateUnchangedBucketSyncStage(parent, saved.PullStage, before)}
	case layout != "" && !saved.PullParts.matches(layout, download):
		row.Status, row.Detail = "changed", "multipart layout differs from the restore checkpoint"
		return bucketSyncPreflightStage{reclaim: estimateUnchangedBucketSyncStage(parent, saved.PullStage, before)}
	}
	mode := os.O_RDWR
	if layout == "" {
		mode = os.O_RDONLY
	}
	stage, err := openBucketSyncRetainedStage(parent, saved.PullStage, before, mode)
	if errors.Is(err, fs.ErrNotExist) {
		return noProgress
	}
	if errors.Is(err, errBucketSyncPullDestination) {
		row.Status, row.Detail = "local_conflict", "restore stage changed during preflight"
		return noProgress
	}
	if err != nil {
		row.Status, row.Detail = "local_unreadable", redactErrorText(err.Error())
		return noProgress
	}
	defer closeBucketResource(stage)

	if layout == "" {
		after, err := parent.Lstat(saved.PullStage)
		if err != nil || !sameBucketSyncStage(before, after) {
			return noProgress
		}
		if after.Size() != entry.Remote.SizeBytes {
			if detail := bucketSyncStageRemovalBlocker(parent, saved.PullStage, after); detail != "" {
				row.Status, row.Detail = "local_conflict", detail
			}
			return noProgress
		}
		if detail := bucketSyncStagePublicationBlocker(parent, saved.PullStage, after); detail != "" {
			row.Status, row.Detail = "local_conflict", detail
			return noProgress
		}
		return bucketSyncPreflightStage{mayPublishInPlace: true}
	}
	if !hasProgress {
		return noProgress
	}
	completed, partial, err := verifyBucketSyncPullParts(ctx, stage, download, slices.Clone(saved.PullParts.Completed), saved.PullParts.Prefixes, &progress)
	if err != nil {
		row.Status, row.Detail = "local_unreadable", redactErrorText(err.Error())
		return noProgress
	}
	after, err := parent.Lstat(saved.PullStage)
	if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() ||
		!before.ModTime().Equal(after.ModTime()) || before.Mode() != after.Mode() || checkBucketDownloadLinkCount(after) != nil {
		row.Status, row.Detail = "local_conflict", "restore stage changed during preflight"
		return noProgress
	}
	return bucketSyncPreflightStage{verifiedBytes: completed + partial}
}

// checkBucketSyncBatch requests fallback only for servers without the route or
// buckets that explicitly require gateway reads.
func checkBucketSyncBatch(ctx context.Context, client bucketSyncPreflightClient, plan bucketSyncPlan, entries []*bucketSyncPreflightEntry) bool {
	request := api.ObjectSyncHeadBatchRequest{Entries: make([]api.ObjectSyncHeadTarget, len(entries))}
	for i, entry := range entries {
		request.Entries[i] = api.ObjectSyncHeadTarget{Key: entry.Key, VersionID: entry.Expected.VersionID}
	}
	response, err := client.BatchBucketObjectSyncHead(ctx, plan.App, plan.Bucket, request)
	if err != nil {
		if bucketSyncHeadUnavailable(err) {
			return true
		}
		var problem *api.APIError
		errors.As(err, &problem)
		detail := "could not obtain batch metadata"
		if problem != nil && problem.Problem.Status != 0 {
			detail = fmt.Sprintf("batch metadata request returned HTTP %d", problem.Problem.Status)
		}
		for _, row := range entries {
			row.Detail = detail
		}
		return false
	}
	if !slices.EqualFunc(request.Entries, response.Entries, func(want api.ObjectSyncHeadTarget, got api.ObjectSyncHeadResult) bool {
		return want == got.ObjectSyncHeadTarget
	}) {
		for _, row := range entries {
			row.Detail = "batch metadata response did not match the requested entries"
		}
		return false
	}
	for i, result := range response.Entries {
		row := entries[i]
		switch {
		case result.Status == api.ObjectSyncHeadMissing && result.SizeBytes == nil && result.ETag == "":
			row.Status, row.Detail = "missing", "planned object revision is unavailable"
		case result.Status == api.ObjectSyncHeadObserved && result.SizeBytes != nil && *result.SizeBytes >= 0 && objectstorage.ValidExactETag(result.ETag):
			compareBucketSyncRemote(row, &bucketSyncRemoteObject{
				ETag: result.ETag, SizeBytes: *result.SizeBytes, VersionID: result.VersionID,
			})
		default:
			row.Detail = "batch metadata could not verify the revision"
		}
	}
	return false
}

func bucketSyncHeadUnavailable(err error) bool {
	var problem *api.APIError
	return routeNotOffered(err) || errors.As(err, &problem) && problem.Problem.Status == http.StatusNotImplemented &&
		problem.Problem.Code == "object_storage_unsupported"
}

func checkBucketSyncRemote(ctx context.Context, client bucketTransferClient, plan bucketSyncPlan, row *bucketSyncPreflightEntry) {
	ctx, cancel := context.WithTimeout(ctx, bucketSyncPreflightTimeout)
	defer cancel()
	response, err := openBucketDownloadHead(ctx, client, bucketTransferOptions{
		app: plan.App, bucket: plan.Bucket, key: row.Key, versionID: row.Expected.VersionID,
	})
	if err != nil {
		var remote *api.APIError
		if errors.As(err, &remote) && remote.Problem.Status == http.StatusNotFound && remote.Problem.Code == "object_storage_not_found" {
			row.Status, row.Detail = "missing", "planned object revision is unavailable"
		} else if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			row.Detail = "metadata request timed out"
		} else if remote != nil && remote.Problem.Status != 0 {
			row.Detail = fmt.Sprintf("signing the metadata request returned HTTP %d", remote.Problem.Status)
		} else {
			row.Detail = "could not obtain remote metadata"
		}
		return
	}
	defer func() { _ = response.Body.Close() }()

	markers := response.Header.Values("X-Amz-Delete-Marker")
	deleteMarker := len(markers) == 1 && markers[0] == "true"
	switch {
	case response.StatusCode == http.StatusNotFound,
		response.StatusCode == http.StatusMethodNotAllowed && deleteMarker:
		row.Status, row.Detail = "missing", "planned object revision is unavailable"
		return
	case response.StatusCode != http.StatusOK:
		row.Detail = fmt.Sprintf("metadata request returned HTTP %d", response.StatusCode)
		return
	case len(markers) > 0 && (len(markers) != 1 || markers[0] != "false"):
		row.Detail = "metadata response has an unexpected delete marker header"
		return
	}

	etag, err := bucketTransferETag(response)
	if err != nil || !objectstorage.ValidExactETag(etag) {
		row.Detail = "metadata response lacks a strong ETag"
		return
	}
	if response.ContentLength < 0 {
		row.Detail = "metadata response lacks an object size"
		return
	}
	observed := &bucketSyncRemoteObject{ETag: etag, SizeBytes: response.ContentLength}
	if row.Expected.VersionID != "" {
		observed.VersionID, err = bucketTransferVersion(response, "")
		if err != nil || observed.VersionID == "" {
			row.Detail = "metadata response lacks a valid version acknowledgment"
			return
		}
	}
	compareBucketSyncRemote(row, observed)
}

func compareBucketSyncRemote(row *bucketSyncPreflightEntry, observed *bucketSyncRemoteObject) {
	row.Observed = observed
	switch {
	case observed.VersionID != row.Expected.VersionID:
		row.Status, row.Detail = "changed", "version ID differs from the plan"
	case observed.ETag != row.Expected.ETag:
		row.Status, row.Detail = "changed", "ETag differs from the plan"
	case observed.SizeBytes != row.Expected.SizeBytes:
		row.Status, row.Detail = "changed", "size differs from the plan"
	default:
		row.Status = "ready"
	}
}

// Current-object restores need an ETag-bound read, checksum-enabled where the
// storage offers it. The
// multipart planner also requires this capability. Version-pinned reads use
// their own selector, and verified local stages bypass remote checks.
func checkBucketSyncReadCapability(ctx context.Context, client bucketTransferClient, plan bucketSyncPlan, rows []bucketSyncPreflightEntry) *bucketSyncPreflightReadCapability {
	var probe *bucketSyncPreflightEntry
	for i := range rows {
		row := &rows[i]
		if row.Expected.VersionID == "" && (row.Status == "ready" && row.Observed != nil ||
			row.Status == "insufficient_space" || row.Status == "space_unverified") {
			probe = row
			break
		}
	}
	if probe == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, bucketSyncPreflightTimeout)
	defer cancel()

	catalog, err := client.ListObjectBuckets(ctx, plan.App)
	result := bucketSyncPreflightReadCapability{
		Status: "unverified",
		Detail: "could not check the bucket's verified read capability",
	}
	if err == nil {
		index := slices.IndexFunc(catalog.Items, func(bucket api.ObjectBucket) bool { return bucket.ID == plan.Bucket })
		switch {
		case index < 0:
			result.Detail = "the planned bucket was not found in the app's bucket catalog; verified read capability is unknown"
		case catalog.Items[index].VerifiedDownloadSHA256:
			return &bucketSyncPreflightReadCapability{Status: "supported"}
		default:
			// The pull falls back to a read selected by the planned ETag. Some
			// storage refuses to sign that too; signing reads no data.
			_, err := signBucketDownload(ctx, client, bucketTransferOptions{app: plan.App, bucket: plan.Bucket},
				api.ObjectSignRequest{Method: http.MethodGet, Key: probe.Key, IfMatch: probe.Expected.ETag})
			switch {
			case err == nil:
				return &bucketSyncPreflightReadCapability{
					Status: "supported",
					Detail: "this bucket's storage serves no SHA-256 checksums; downloads are checked by ETag and size",
				}
			case objectStorageUnsupported(err):
				result.Status = "read_unsupported"
				result.Detail = "the planned bucket's storage serves neither checksum-enabled nor ETag-bound reads, which current-object restores need"
			}
		}
	}
	for i := range rows {
		row := &rows[i]
		if row.Status == "ready" && row.Expected.VersionID == "" && row.Observed != nil {
			row.Status, row.Detail = result.Status, result.Detail
		}
	}
	return &result
}

func renderBucketSyncPreflight(w io.Writer, report bucketSyncPreflightReport) error {
	if len(report.Entries) == 0 {
		if _, err := fmt.Fprintln(w, "No planned downloads to check."); err != nil {
			return err
		}
	} else {
		table := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(table, "STATUS\tKEY\tPATH\tDETAIL")
		for _, entry := range report.Entries {
			_, _ = fmt.Fprintf(table, "%s\t%q\t%q\t%s\n", entry.Status, entry.Key, entry.Path, entry.Detail)
		}
		if err := table.Flush(); err != nil {
			return err
		}
	}
	for _, filesystem := range report.Filesystems {
		available := "available space unknown"
		if filesystem.AvailableBytes != nil {
			available = fmt.Sprintf("%d bytes available", *filesystem.AvailableBytes)
		}
		if filesystem.ReclaimableBytes != 0 {
			available += fmt.Sprintf(", estimated %d reclaimable bytes", filesystem.ReclaimableBytes)
		}
		if filesystem.MinFreeBytes != 0 {
			available += fmt.Sprintf(", %d-byte free-space floor", filesystem.MinFreeBytes)
		}
		if _, err := fmt.Fprintf(w, "Filesystem at %q  %s  %d bytes required, %s\n",
			filesystem.Directory, filesystem.Status, filesystem.RequiredBytes, available); err != nil {
			return err
		}
	}
	if capability := report.ReadCapability; capability != nil && capability.Detail != "" {
		if _, err := fmt.Fprintf(w, "Bucket read capability %s  %s\n", capability.Status, capability.Detail); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintf(w, "Plan SHA-256 %s\n", report.PlanSHA256)
	return err
}
