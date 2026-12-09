package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"golang.org/x/sync/errgroup"
)

type bucketSyncApplyReport struct {
	App                string                  `json:"app"`
	Bucket             string                  `json:"bucket_id"`
	Entries            []bucketSyncApplyResult `json:"entries"`
	Direction          string                  `json:"direction,omitempty"`
	AsOf               time.Time               `json:"as_of,omitzero"`
	CandidateDirectory string                  `json:"candidate_directory,omitempty"`
	BackupDirectory    string                  `json:"backup_directory,omitempty"`
	PreserveDirectory  string                  `json:"preserve_directory,omitempty"`
}

type bucketSyncApplyResult struct {
	Key       string `json:"key"`
	Path      string `json:"path,omitempty"`
	Action    string `json:"action"`
	Status    string `json:"status"`
	Detail    string `json:"detail,omitempty"`
	ETag      string `json:"etag,omitempty"`
	Version   string `json:"version_id,omitempty"`
	UploadID  string `json:"upload_id,omitempty"`
	Resumable bool   `json:"resumable,omitempty"`
}

type bucketSyncApplyClient interface {
	bucketTransferClient
	GetObjectWriteReceipt(ctx context.Context, app, bucket, id string) (api.ObjectWriteReceipt, error)
}

type bucketSyncApplyOptions struct {
	resume, streamMultipart, repairMissing bool
	publishOnly                            bool
	parallel                               int
	stagingLimit                           int64
	minFreeBytes                           int64
	spaceProbe                             bucketSyncSpaceProbe
	wrapPullStage                          func(*os.File) bucketSyncPullStage
	receiptChecksums                       map[string]string
	candidateDirectory                     string
}

func cmdBucketSyncApply(args []string) int {
	if len(args) == 0 || args[0] == "" {
		PrintUsage(osStderr, bucketSyncUsage, "bucket")
		return 1
	}
	fs := newFlagSet("bucket sync apply", flag.ContinueOnError)
	setFlagOutput(fs, osStderr)
	confirm := fs.Bool("confirm", false, "apply the reviewed sync plan")
	expectedDigest := fs.String("plan-sha256", "", "require the reviewed plan's SHA-256 digest")
	resume := fs.Bool("resume", false, "continue the saved sync run")
	publishOnly := fs.Bool("publish-only", false, "publish verified staged downloads offline")
	repairMissing := fs.Bool("repair-missing", false, "restore missing downloads using a checkpoint or receipt")
	receiptPath := fs.String("receipt", "", "use an exported restore receipt")
	directory := fs.String("directory", "", "inspect a copied restore directory with --receipt")
	stageChanged := fs.String("stage-changed", "", "stage verified replacements for changed files in a separate directory")
	parallel := fs.Int("parallel", 1, "transfer files concurrently")
	stagingBytes := fs.String("max-staging-bytes", "", "limit temporary transfer data, for example 8GiB")
	minFree := fs.String("min-free-bytes", "", "keep this much free space during restores")
	streamMultipart := fs.Bool("stream-multipart", false, "stage one verified part at a time for multipart uploads")
	progressFlag := fs.String("progress", "off", "live sync progress on stderr (off, plain or ndjson)")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 {
		PrintUsage(osStderr, bucketSyncUsage, "bucket")
		return 1
	}
	if !*confirm {
		return printErr("Could not apply bucket sync", errors.New("review the saved plan and supply --confirm"))
	}
	if flagWasSet(fs, "plan-sha256") && !validBucketFileHash(*expectedDigest) {
		return printErr("Could not apply bucket sync", errors.New("--plan-sha256 requires 64 lowercase hexadecimal characters"))
	}
	for _, name := range []string{"receipt", "directory", "stage-changed"} {
		if fs.Lookup(name).Value.String() == "" && flagWasSet(fs, name) {
			return printErr("Could not apply bucket sync", fmt.Errorf("--%s requires a path", name))
		}
	}
	if *receiptPath != "" && !*repairMissing && *stageChanged == "" {
		return printErr("Could not apply bucket sync", errors.New("--receipt requires --repair-missing or --stage-changed"))
	}
	if *stageChanged != "" {
		if *receiptPath == "" || *repairMissing {
			return printErr("Could not apply bucket sync", errors.New("--stage-changed requires --receipt and is mutually exclusive with --repair-missing"))
		}
		absolute, err := filepath.Abs(*stageChanged)
		if err != nil {
			return printErr("Could not resolve candidate directory", err)
		}
		*stageChanged = absolute
	}
	if *directory != "" {
		if *receiptPath == "" {
			return printErr("Could not apply bucket sync", errors.New("--directory requires --receipt"))
		}
		absolute, err := filepath.Abs(*directory)
		if err != nil {
			return printErr("Could not resolve restore directory", err)
		}
		*directory = absolute
	}
	if *parallel < 1 || *parallel > bucketUploadMaxWorkers {
		return printErr("Could not apply bucket sync", fmt.Errorf("--parallel must be between 1 and %d", bucketUploadMaxWorkers))
	}
	progressMode, err := parseListExportProgress(*progressFlag)
	if err != nil {
		return printErr("Could not apply bucket sync", err)
	}
	var stagingLimit int64
	if flagWasSet(fs, "max-staging-bytes") {
		var err error
		stagingLimit, err = parseBucketSyncByteCount(*stagingBytes)
		if err != nil {
			return printErr("Could not apply bucket sync", fmt.Errorf("--max-staging-bytes %w", err))
		}
	}
	var minFreeBytes int64
	if flagWasSet(fs, "min-free-bytes") {
		minFreeBytes, err = parseBucketSyncByteCount(*minFree)
		if err != nil {
			return printErr("Could not apply bucket sync", fmt.Errorf("--min-free-bytes %w", err))
		}
	}
	plan, digest, err := readSavedBucketSyncPlanAt(args[0], *directory)
	if err != nil {
		return printErr("Could not read bucket sync plan", err)
	}
	if *expectedDigest != "" && digest != *expectedDigest {
		return printErr("Could not apply bucket sync", fmt.Errorf("saved plan SHA-256 %s differs from reviewed SHA-256 %s", digest, *expectedDigest))
	}
	if minFreeBytes > 0 && plan.Direction != "pull" {
		return printErr("Could not apply bucket sync", errors.New("--min-free-bytes requires a saved pull plan"))
	}
	if plan.Direction == "pull" && *streamMultipart {
		return printErr("Could not apply bucket sync", errors.New("--stream-multipart applies to uploads"))
	}
	if *repairMissing && (plan.Direction != "pull" || !*resume && *receiptPath == "") {
		return printErr("Could not apply bucket sync", errors.New("--repair-missing requires a saved pull plan and either --resume or --receipt"))
	}
	if *stageChanged != "" && plan.Direction != "pull" {
		return printErr("Could not apply bucket sync", errors.New("--stage-changed requires a saved pull plan"))
	}
	options := bucketSyncApplyOptions{
		resume: *resume, parallel: *parallel, stagingLimit: stagingLimit, minFreeBytes: minFreeBytes,
		streamMultipart: *streamMultipart, repairMissing: *repairMissing, publishOnly: *publishOnly,
		candidateDirectory: *stageChanged,
	}
	if *receiptPath != "" {
		if *publishOnly {
			return printErr("Could not apply bucket sync", errors.New("--publish-only uses the saved plan's original checkpoint"))
		}
		options.receiptChecksums, err = readBucketSyncRestoreReceipt(*receiptPath, plan, digest)
		if err != nil {
			return printErr("Could not read bucket sync restore receipt", err)
		}
	}
	var c bucketSyncApplyClient
	if !options.publishOnly {
		c, err = authedClient()
		if err != nil {
			return printErr("Not logged in", err)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	progress := newBucketSyncProgress(osStderr, progressMode, plan.Entries)
	report, err := applyBucketSync(ctx, c, plan, digest, options, progress)
	if err != nil {
		return printErr("Could not apply bucket sync plan", err)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(report)); code != 0 {
			return code
		}
	} else if err := renderBucketSyncApply(osStdout, report); err != nil {
		return printErr("Could not write bucket sync results", err)
	}
	for _, entry := range report.Entries {
		if entry.Status != "completed" && entry.Status != "skipped" && entry.Status != bucketSyncCandidateStaged {
			return 1
		}
	}
	return 0
}

func applyBucketSync(ctx context.Context, c bucketSyncApplyClient, plan bucketSyncPlan, digest string, options bucketSyncApplyOptions, progress *bucketSyncProgress) (bucketSyncApplyReport, error) {
	if options.publishOnly {
		if !options.resume || plan.Direction != "pull" {
			return bucketSyncApplyReport{}, errors.New("--publish-only requires --resume with a saved pull plan")
		}
		if options.receiptChecksums != nil || options.candidateDirectory != "" {
			return bucketSyncApplyReport{}, errors.New("--publish-only uses the saved plan's original checkpoint")
		}
	} else if endpoint, err := validateConfigAPIBase(c.BaseURL()); err != nil || endpoint != plan.APIBase {
		return bucketSyncApplyReport{}, errors.New("saved plan belongs to a different API endpoint")
	}
	var root, source *os.Root
	var err error
	if options.candidateDirectory != "" {
		options.candidateDirectory, err = resolveBucketSyncCandidateDirectory(plan.Directory, options.candidateDirectory)
		if err != nil {
			return bucketSyncApplyReport{}, err
		}
		source, err = openBucketSyncPullRoot(plan.Directory, false)
		if err != nil {
			return bucketSyncApplyReport{}, err
		}
		if source != nil {
			defer closeBucketResource(source)
		}
	} else if plan.Direction != "pull" {
		root, err = openBucketSyncRoot(plan.Directory)
		if err != nil {
			return bucketSyncApplyReport{}, err
		}
		defer closeBucketResource(root)
	}
	var repairDigest string
	if options.receiptChecksums != nil {
		repairDigest = bucketSyncReceiptRepairDigest(plan, digest, options.receiptChecksums, options.candidateDirectory)
	}
	dir, lock, err := openBucketSyncCheckpoint(digest, repairDigest, options.resume)
	if err != nil {
		return bucketSyncApplyReport{}, err
	}
	defer closeBucketResource(lock)
	if root == nil && (options.candidateDirectory == "" || source != nil) {
		targetDirectory := plan.Directory
		if options.candidateDirectory != "" {
			targetDirectory = options.candidateDirectory
		}
		root, err = openBucketSyncPullRoot(targetDirectory, !options.publishOnly)
		if err != nil {
			return bucketSyncApplyReport{}, err
		}
		if root != nil {
			defer closeBucketResource(root)
		}
	}
	progress.start()
	outcome := "stopped"
	defer func() { progress.finish(outcome) }()
	if options.resume && !options.publishOnly && plan.Direction == "pull" && root != nil {
		reclaimBucketSyncPullReplacements(ctx, root, dir, plan.Entries, options.receiptChecksums)
	}
	report := bucketSyncApplyReport{
		App: plan.App, Bucket: plan.Bucket, Direction: plan.Direction, AsOf: plan.AsOf,
		CandidateDirectory: options.candidateDirectory, Entries: make([]bucketSyncApplyResult, len(plan.Entries)),
	}
	group, applyCtx := errgroup.WithContext(ctx)
	var budget *bucketSyncStagingBudget
	if !options.publishOnly {
		budget = newBucketSyncStagingBudget(applyCtx, c, plan.App, options)
	}
	group.SetLimit(options.parallel)
	applyEntry := func(ctx context.Context, job *bucketSyncApplyJob) error {
		entry := plan.Entries[job.index]
		path := bucketSyncEntryCheckpointPath(dir, job.index)
		result, err := applyBucketSyncCheckpointedEntry(ctx, c, root, source, plan, entry, path, options, budget, job.prepared, &job.progress)
		if err != nil {
			return fmt.Errorf("checkpoint %q: %w", entry.Key, err)
		}
		report.Entries[job.index] = result
		job.progress.update(result.Status, 0)
		return nil
	}
	var queued []bucketSyncApplyJob
	// On interruption, queued entries still read their checkpoints for the
	// report. The canceled context prevents them from starting transfers.
	for i, entry := range plan.Entries {
		size, transfer := entry.transferSize()
		if !transfer {
			result := bucketSyncApplyResult{Key: entry.Key, Path: entry.Path, Action: entry.Action, Status: "skipped", Detail: entry.Reason}
			if entry.Remote != nil {
				result.Version = entry.Remote.VersionID
			}
			report.Entries[i] = result
			continue
		}
		job := bucketSyncApplyJob{index: i, progress: bucketSyncFileProgress{run: progress, phase: "queued", size: size}}
		if budget != nil && budget.restoreSpace != nil {
			queued = append(queued, job)
		} else {
			group.Go(func() error { return applyEntry(applyCtx, &job) })
		}
	}
	if len(queued) > 0 {
		err = runBucketSyncRestoreQueue(applyCtx, options.parallel, queued, budget.restoreSpace.wake, applyEntry)
	}
	if groupErr := group.Wait(); groupErr != nil {
		return bucketSyncApplyReport{}, groupErr
	}
	if err != nil {
		return bucketSyncApplyReport{}, err
	}
	if ctx.Err() == nil {
		outcome = "finished"
	}
	return report, nil
}

type bucketSyncApplyJob struct {
	index    int
	progress bucketSyncFileProgress
	prepared *bucketSyncPullPreparation
}

func runBucketSyncRestoreQueue(ctx context.Context, parallel int, queued []bucketSyncApplyJob, wake <-chan struct{}, apply func(context.Context, *bucketSyncApplyJob) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type attempt struct {
		job bucketSyncApplyJob
		err error
	}
	finished := make(chan attempt, parallel)
	waiting := make(map[<-chan struct{}][]bucketSyncApplyJob)
	var firstErr error
	active, canceled := 0, ctx.Done()
	for len(queued) != 0 || active != 0 || len(waiting) != 0 {
		for released, jobs := range waiting {
			select {
			case <-released:
			case <-ctx.Done():
			default:
				continue
			}
			queued = append(queued, jobs...)
			delete(waiting, released)
		}
		for len(queued) != 0 && active < parallel {
			job := queued[0]
			queued = queued[1:]
			active++
			go func() {
				err := apply(ctx, &job)
				finished <- attempt{job, err}
			}()
		}
		select {
		case <-canceled:
			canceled = nil
		case <-wake:
			// Recheck only the reservations released since the last pass.
		case outcome := <-finished:
			active--
			var wait bucketSyncRestoreSpaceWait
			switch {
			case errors.As(outcome.err, &wait):
				outcome.job.progress.update("waiting_for_staging", 0)
				outcome.job.prepared = wait.prepared
				waiting[wait.released] = append(waiting[wait.released], outcome.job)
			case outcome.err != nil && firstErr == nil:
				firstErr = outcome.err
				cancel()
			}
		}
	}
	return firstErr
}

func applyBucketSyncCheckpointedEntry(ctx context.Context, c bucketSyncApplyClient, root, source *os.Root, plan bucketSyncPlan, entry bucketSyncEntry, path string, options bucketSyncApplyOptions, budget *bucketSyncStagingBudget, prepared *bucketSyncPullPreparation, progress *bucketSyncFileProgress) (bucketSyncApplyResult, error) {
	saved, err := loadBucketSyncEntryCheckpoint(path, entry)
	if err != nil {
		return bucketSyncApplyResult{}, err
	}
	if entry.Action == "would_download" {
		if options.candidateDirectory != "" {
			return applyBucketSyncStageChangedEntry(ctx, c, source, root, plan, entry, path, saved, options.receiptChecksums[entry.Path], budget, prepared, progress)
		}
		if options.receiptChecksums != nil {
			return applyBucketSyncReceiptRepairEntry(ctx, c, root, plan, entry, path, saved, options.receiptChecksums[entry.Path], budget, prepared, progress)
		}
		return applyBucketSyncPullEntry(ctx, c, root, plan, entry, path, saved, options, budget, prepared, progress)
	}
	if saved.Result.Status == "completed" || saved.Result.Status == "conflict" || ctx.Err() != nil && saved.Result.Status != "" {
		return saved.Result, nil
	}
	previous := saved
	if saved.Transfer == "single" {
		progress.update("checking_receipt", 0)
		saved.Result = reconcileBucketSyncSinglePut(ctx, c, plan, entry, saved.Result)
	} else {
		var checkpointErr error
		recordTransfer := func(id string, multipart bool) error {
			saved.Transfer = "single"
			if multipart {
				saved.Transfer = "multipart"
			}
			saved.Result = bucketSyncApplyResult{
				Key: entry.Key, Action: entry.Action, Status: "pending", UploadID: id, Resumable: multipart,
			}
			checkpointErr = writeBucketSyncCheckpoint(path, saved)
			if checkpointErr == nil {
				progress.update("uploading", 0)
			}
			return checkpointErr
		}
		var resumeID string
		if saved.Transfer == "multipart" {
			resumeID = saved.Result.UploadID
		}
		saved.Result = applyBucketSyncEntry(ctx, c, root, plan, entry, resumeID, recordTransfer, budget, progress)
		if checkpointErr != nil {
			return saved.Result, checkpointErr
		}
		if saved.Result.UploadID == "" {
			saved.Result.UploadID = resumeID
		}
	}
	if saved != previous && saved.Result.Status != "not_attempted" {
		err = writeBucketSyncCheckpoint(path, saved)
	}
	return saved.Result, err
}

func reconcileBucketSyncSinglePut(ctx context.Context, c bucketSyncApplyClient, plan bucketSyncPlan, entry bucketSyncEntry, result bucketSyncApplyResult) bucketSyncApplyResult {
	result.Status, result.Detail = "pending", "The single PUT is awaiting a confirmed write receipt."
	if !validBucketUploadID(result.UploadID) {
		return result
	}
	receipt, err := c.GetObjectWriteReceipt(ctx, plan.App, plan.Bucket, result.UploadID)
	if err != nil || receipt.ID != result.UploadID || receipt.BucketID != plan.Bucket ||
		receipt.Key != entry.Key || receipt.Operation != "put" || receipt.Bytes != entry.Local.SizeBytes {
		return result
	}
	switch {
	case receipt.Status == "completed" && validBucketPartETag(receipt.ETag):
		result.Status, result.Detail, result.ETag = "completed", "", receipt.ETag
	case receipt.Status == "failed":
		result.Status, result.Detail = "failed", "The write receipt records a failed PUT."
	}
	return result
}

func applyBucketSyncEntry(ctx context.Context, c bucketTransferClient, root *os.Root, plan bucketSyncPlan, entry bucketSyncEntry, resumeID string, beforeUpload func(string, bool) error, budget *bucketSyncStagingBudget, progress *bucketSyncFileProgress) bucketSyncApplyResult {
	result := bucketSyncApplyResult{Key: entry.Key, Action: entry.Action, Status: "skipped"}
	var conditions api.ObjectWriteConditions
	switch entry.Action {
	case "would_upload":
		conditions.IfNoneMatch = "*"
	case "would_replace":
		if !objectstorage.ValidExactETag(entry.Remote.ETag) {
			result.Status, result.Detail = "failed", "Replacement requires a strong, quoted destination ETag."
			return result
		}
		conditions.IfMatch = entry.Remote.ETag
	default:
		return result
	}
	if err := ctx.Err(); err != nil {
		result.Status, result.Detail = "not_attempted", err.Error()
		return result
	}
	o := bucketTransferOptions{
		action: "upload", app: plan.App, bucket: plan.Bucket, key: entry.Key,
		path:        filepath.Join(plan.Directory, filepath.FromSlash(entry.Local.Path)),
		contentType: uploadContentTypeFor(entry.Key, entry.Local.Path), conditions: conditions,
		resumeID: resumeID, beforeUpload: beforeUpload, parallel: 1,
	}
	if progress.run != nil {
		o.multipartProgress = progress.multipart
	}
	progress.update("waiting_for_staging", 0)
	var stagingErr bucketStagingLimitError
	release, err := budget.reserve(ctx, c.BaseURL(), &o, *entry.Local)
	if err != nil {
		result.Status, result.Detail = "failed", redactErrorText(err.Error())
		switch {
		case errors.As(err, &stagingErr):
			result.Status = bucketSyncStagingBudgetExceeded
		case ctx.Err() != nil:
			result.Status = "not_attempted"
		}
		return result
	}
	defer release()
	fileCtx, cancel := context.WithTimeout(ctx, api.ObjectTransferTimeout)
	defer cancel()
	progress.update("verifying", 0)
	file, closeSource, err := bucketSyncUploadSource(fileCtx, root, *entry.Local, o.multipartSourceSHA256 != "")
	if err != nil {
		result.Status, result.Detail = "failed", redactErrorText(err.Error())
		if errors.Is(err, errBucketSyncSourceChanged) {
			result.Status = "source_changed"
		}
		return result
	}
	defer closeSource()
	transfer, err := uploadBucketFile(fileCtx, c, o, file, entry.Local.SizeBytes)
	result.ETag, result.Version, result.UploadID = transfer.ETag, transfer.VersionID, transfer.UploadID
	if err == nil {
		result.Status = "completed"
		return result
	}
	result.Detail = redactErrorText(err.Error())
	switch {
	case transfer.Status == "rejected" || bucketSyncWriteConflict(err):
		result.Status = "conflict"
	case errors.Is(err, errBucketUploadSourceChanged) && o.multipartSourceSHA256 != "":
		result.Status = "source_changed"
		result.Resumable = transfer.multipart && bucketSyncHasCheckpoint(c.BaseURL(), transfer.UploadID, o, *entry.Local)
	case errors.As(err, &stagingErr):
		result.Status = bucketSyncStagingBudgetExceeded
		result.Resumable = transfer.multipart && bucketSyncHasCheckpoint(c.BaseURL(), transfer.UploadID, o, *entry.Local)
	case transfer.Status == "pending":
		result.Status = "pending"
		result.Resumable = transfer.multipart && bucketSyncHasCheckpoint(c.BaseURL(), transfer.UploadID, o, *entry.Local)
	default:
		result.Status = "failed"
	}
	return result
}

func bucketSyncUploadSource(ctx context.Context, root *os.Root, local bucketSyncLocalFile, streamMultipart bool) (*os.File, func(), error) {
	if streamMultipart {
		file, err := openBucketSyncSource(root, local)
		if err != nil {
			return nil, nil, err
		}
		return file, func() { _ = file.Close() }, nil
	}
	staged, err := os.CreateTemp("", "gregale-bucket-sync-*")
	if err != nil {
		return nil, nil, err
	}
	// Keep staged bytes private. Unlink while open where the filesystem allows it.
	unlinked := os.Remove(staged.Name()) == nil
	cleanup := func() {
		_ = staged.Close()
		if !unlinked {
			_ = os.Remove(staged.Name())
		}
	}
	if _, err := copyBucketSyncSource(ctx, root, local, staged); err != nil {
		cleanup()
		return nil, nil, err
	}
	if _, err := staged.Seek(0, io.SeekStart); err != nil {
		cleanup()
		return nil, nil, err
	}
	return staged, cleanup, nil
}

func bucketSyncWriteConflict(err error) bool {
	var httpErr bucketCapabilityHTTPError
	if errors.As(err, &httpErr) && httpErr == http.StatusPreconditionFailed {
		return true
	}
	var apiErr *api.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Problem.Code {
		case "object_storage_precondition_failed", "object_storage_conditional_conflict", "object_storage_conditional_not_found":
			return true
		}
	}
	return false
}

func bucketSyncHasCheckpoint(base, id string, o bucketTransferOptions, local bucketSyncLocalFile) bool {
	_, err := bucketSyncMultipartCheckpoint(base, id, o, local)
	return err == nil
}

func bucketSyncMultipartCheckpoint(base, id string, o bucketTransferOptions, local bucketSyncLocalFile) (bucketUploadCheckpoint, error) {
	path, err := bucketUploadCheckpointPath(base, id)
	if err != nil {
		return bucketUploadCheckpoint{}, err
	}
	cp, err := loadBucketUploadCheckpoint(path)
	if err != nil {
		return bucketUploadCheckpoint{}, err
	}
	if cp.APIBase != base || cp.UploadID != id || cp.App != o.app || cp.Bucket != o.bucket ||
		cp.Key != o.key || cp.Size != local.SizeBytes || cp.SHA256 != local.SHA256 || cp.writeConditions() != o.conditions {
		return bucketUploadCheckpoint{}, errors.New("multipart checkpoint does not match the saved sync entry")
	}
	return cp, nil
}

func renderBucketSyncApply(w io.Writer, report bucketSyncApplyReport) error {
	if len(report.Entries) == 0 {
		_, err := fmt.Fprintln(w, "No entries in this plan.")
		return err
	}
	table := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	if report.Direction == "pull" {
		if report.CandidateDirectory != "" {
			if _, err := fmt.Fprintf(w, "Recovery candidates in %q\n", report.CandidateDirectory); err != nil {
				return err
			}
		}
		if report.BackupDirectory != "" {
			if _, err := fmt.Fprintf(w, "Backups in %q\n", report.BackupDirectory); err != nil {
				return err
			}
		}
		if report.PreserveDirectory != "" {
			if _, err := fmt.Fprintf(w, "Displaced replacements in %q\n", report.PreserveDirectory); err != nil {
				return err
			}
		}
		historical := !report.AsOf.IsZero()
		_, _ = fmt.Fprint(table, "STATUS\tKEY\tPATH\t")
		if historical {
			_, _ = fmt.Fprint(table, "VERSION_ID\t")
		}
		_, _ = fmt.Fprintln(table, "DETAIL")
		for _, entry := range report.Entries {
			_, _ = fmt.Fprintf(table, "%s\t%q\t%q\t", entry.Status, entry.Key, entry.Path)
			if historical {
				_, _ = fmt.Fprintf(table, "%s\t", entry.Version)
			}
			_, _ = fmt.Fprintf(table, "%q\n", entry.Detail)
		}
		return table.Flush()
	}
	_, _ = fmt.Fprintln(table, "STATUS\tKEY\tUPLOAD_ID\tDETAIL")
	for _, entry := range report.Entries {
		detail := entry.Detail
		if entry.Resumable {
			detail += " Rerun bucket sync apply with --resume."
		}
		_, _ = fmt.Fprintf(table, "%s\t%q\t%q\t%q\n", entry.Status, entry.Key, entry.UploadID, detail)
	}
	return table.Flush()
}
