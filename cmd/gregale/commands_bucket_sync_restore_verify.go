package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"text/tabwriter"
	"time"
)

type bucketSyncRestoreVerification struct {
	App       string                               `json:"app"`
	Bucket    string                               `json:"bucket_id"`
	Directory string                               `json:"directory"`
	AsOf      time.Time                            `json:"as_of,omitzero"`
	Verified  bool                                 `json:"verified"`
	Entries   []bucketSyncRestoreVerificationEntry `json:"entries"`

	receiptFiles []bucketSyncLocalFile
}

type bucketSyncRestoreVerificationEntry struct {
	Key           string `json:"key"`
	Path          string `json:"path"`
	VersionID     string `json:"version_id,omitempty"`
	Status        string `json:"status"`
	RestoreStatus string `json:"restore_status,omitempty"`
	Detail        string `json:"detail,omitempty"`
}

func cmdBucketSyncVerify(args []string) int {
	if len(args) == 0 || args[0] == "" {
		PrintUsage(osStderr, bucketSyncUsage, "bucket")
		return 1
	}
	flags := newFlagSet("bucket sync verify", flag.ContinueOnError)
	setFlagOutput(flags, osStderr)
	exportPath := flags.String("export-receipt", "", "save a new receipt after verifying the restore")
	receiptPath := flags.String("receipt", "", "verify against an exported restore receipt")
	directory := flags.String("directory", "", "verify a copied restore directory with --receipt")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		PrintUsage(osStderr, bucketSyncUsage, "bucket")
		return 1
	}
	for _, name := range []string{"export-receipt", "receipt", "directory"} {
		if flags.Lookup(name).Value.String() == "" && flagWasSet(flags, name) {
			return printErr("Could not verify bucket sync restore", fmt.Errorf("--%s requires a path", name))
		}
	}
	if *receiptPath != "" && *exportPath != "" {
		return printErr("Could not verify bucket sync restore", errors.New("--receipt and --export-receipt are mutually exclusive"))
	}
	if *directory != "" {
		if *receiptPath == "" {
			return printErr("Could not verify bucket sync restore", errors.New("--directory requires --receipt"))
		}
		absolute, err := filepath.Abs(*directory)
		if err != nil {
			return printErr("Could not resolve restore directory", err)
		}
		*directory = absolute
	}
	plan, digest, err := readSavedBucketSyncPlanAt(args[0], *directory)
	if err != nil {
		return printErr("Could not read bucket sync plan", err)
	}
	if plan.Direction != "pull" {
		return printErr("Could not verify bucket sync restore", errors.New("verification requires a saved pull plan"))
	}
	options := bucketSyncRestoreVerificationOptions{export: *exportPath != ""}
	if *receiptPath != "" {
		options.receiptChecksums, err = readBucketSyncRestoreReceipt(*receiptPath, plan, digest)
		if err != nil {
			return printErr("Could not read bucket sync restore receipt", err)
		}
	}
	report, err := verifyBucketSyncRestore(context.Background(), plan, digest, options)
	if err != nil {
		return printErr("Could not verify bucket sync restore", err)
	}
	if report.Verified && options.export {
		receipt := bucketSyncRestoreReceipt{
			Version: bucketSyncRestoreReceiptVersion, PlanSHA256: digest, Files: report.receiptFiles,
		}
		if err := writeNewPrivateJSONFile(*exportPath, receipt); err != nil {
			return printErr("Could not export bucket sync restore receipt", err)
		}
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(report)); code != 0 {
			return code
		}
	} else if err := renderBucketSyncRestoreVerification(osStdout, report); err != nil {
		return printErr("Could not write bucket sync verification", err)
	}
	if !report.Verified {
		return 1
	}
	return 0
}

type bucketSyncRestoreVerificationOptions struct {
	receiptChecksums map[string]string
	export           bool
}

func verifyBucketSyncRestore(ctx context.Context, plan bucketSyncPlan, digest string, options bucketSyncRestoreVerificationOptions) (bucketSyncRestoreVerification, error) {
	var dir string
	if options.receiptChecksums == nil {
		var err error
		dir, err = findBucketSyncCheckpoint(digest)
		if err != nil {
			return bucketSyncRestoreVerification{}, err
		}
	}
	var root *os.Root
	var rootErr error
	var originalRoot os.FileInfo
	if dir != "" || options.receiptChecksums != nil {
		root, rootErr = openBucketSyncPullRoot(plan.Directory, false)
		if root != nil {
			defer closeBucketResource(root)
			originalRoot, rootErr = root.Stat(".")
		}
	}
	report := bucketSyncRestoreVerification{
		App: plan.App, Bucket: plan.Bucket, Directory: plan.Directory, AsOf: plan.AsOf, Verified: true,
		Entries: []bucketSyncRestoreVerificationEntry{},
	}
	if options.export {
		report.receiptFiles = []bucketSyncLocalFile{}
	}
	for i, entry := range plan.Entries {
		if entry.Action != "would_download" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return bucketSyncRestoreVerification{}, err
		}
		var checkpoint string
		if dir != "" {
			checkpoint = bucketSyncEntryCheckpointPath(dir, i)
		}
		result, checksum := verifyBucketSyncRestoreEntry(ctx, root, rootErr, checkpoint, entry, options.receiptChecksums[entry.Path])
		report.Entries = append(report.Entries, result)
		report.Verified = report.Verified && result.Status == "verified"
		if options.export && result.Status == "verified" {
			report.receiptFiles = append(report.receiptFiles, bucketSyncLocalFile{Path: entry.Path, SizeBytes: entry.Remote.SizeBytes, SHA256: checksum})
		}
	}
	if originalRoot != nil {
		current, err := os.Lstat(plan.Directory)
		if err != nil || !current.IsDir() || !os.SameFile(originalRoot, current) {
			return bucketSyncRestoreVerification{}, errors.New("restore directory changed during verification")
		}
	}
	return report, nil
}

func verifyBucketSyncRestoreEntry(ctx context.Context, root *os.Root, rootErr error, checkpoint string, entry bucketSyncEntry, checksum string) (bucketSyncRestoreVerificationEntry, string) {
	result := bucketSyncRestoreVerificationEntry{
		Key: entry.Key, Path: entry.Path, VersionID: entry.Remote.VersionID, Status: "not_restored",
	}
	if checkpoint != "" {
		saved, err := loadBucketSyncEntryCheckpoint(checkpoint, entry)
		if err != nil {
			result.Status, result.Detail = "unreadable", redactErrorText(err.Error())
			return result, ""
		}
		checksum = saved.PullRepairSHA256
		if saved.Result.Status == "completed" {
			checksum = saved.PullSHA256
		} else {
			result.RestoreStatus = saved.Result.Status
		}
	}
	if checksum == "" {
		return result, ""
	}
	err := rootErr
	if err == nil {
		err = verifyBucketSyncRestoredFile(ctx, root, bucketSyncLocalFile{
			Path: entry.Path, SizeBytes: entry.Remote.SizeBytes, SHA256: checksum,
		})
	}
	switch {
	case err == nil:
		result.Status = "verified"
	case errors.Is(err, fs.ErrNotExist):
		result.Status = "missing"
	case errors.Is(err, errBucketSyncSourceChanged), errors.Is(err, errBucketSyncPullDestination):
		result.Status, result.Detail = "changed", "file differs from its restore checkpoint"
		if checkpoint == "" {
			result.Detail = "file differs from its restore receipt"
		}
	default:
		result.Status, result.Detail = "unreadable", redactErrorText(err.Error())
	}
	return result, checksum
}

func verifyBucketSyncRestoredFile(ctx context.Context, root *os.Root, local bucketSyncLocalFile) error {
	matches, err := inspectBucketSyncRestoredFile(ctx, root, local)
	if err == nil && !matches {
		return errBucketSyncSourceChanged
	}
	return err
}

// Report a mismatch only after inspecting a stable regular file.
func inspectBucketSyncRestoredFile(ctx context.Context, root *os.Root, local bucketSyncLocalFile) (bool, error) {
	fingerprint, err := fingerprintBucketSyncRestoredFile(ctx, root, local.Path, &local.SizeBytes)
	return err == nil && fingerprint.SizeBytes == local.SizeBytes && (local.SHA256 == "" || fingerprint.SHA256 == local.SHA256), err
}

type bucketSyncFileFingerprint struct {
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256"`
}

// With an expected size, skip hashing when the observed size already differs.
func fingerprintBucketSyncRestoredFile(ctx context.Context, root *os.Root, filePath string, expectedSize *int64) (bucketSyncFileFingerprint, error) {
	if root == nil {
		return bucketSyncFileFingerprint{}, fs.ErrNotExist
	}
	directory, name := path.Dir(filePath), path.Base(filePath)
	parent, err := openBucketSyncPullDirectory(root, directory, false)
	if err != nil {
		return bucketSyncFileFingerprint{}, err
	}
	defer closeBucketResource(parent)
	before, err := parent.Lstat(name)
	if err != nil {
		return bucketSyncFileFingerprint{}, err
	}
	if !before.Mode().IsRegular() {
		return bucketSyncFileFingerprint{}, errBucketSyncPullDestination
	}
	fingerprint := bucketSyncFileFingerprint{SizeBytes: before.Size()}
	if expectedSize == nil || fingerprint.SizeBytes == *expectedSize {
		local := bucketSyncLocalFile{Path: name, SizeBytes: fingerprint.SizeBytes}
		fingerprint.SHA256, err = copyBucketSyncSource(ctx, parent, local, io.Discard)
		if err != nil {
			return bucketSyncFileFingerprint{}, err
		}
	}
	// Reopen through the restore root to catch directory or file replacement
	// while the bytes were being hashed.
	current, err := openBucketSyncPullDirectory(root, directory, false)
	if err != nil {
		return bucketSyncFileFingerprint{}, err
	}
	defer closeBucketResource(current)
	after, err := current.Lstat(name)
	if err != nil {
		return bucketSyncFileFingerprint{}, err
	}
	if !after.Mode().IsRegular() || !os.SameFile(before, after) || after.Size() != before.Size() ||
		!after.ModTime().Equal(before.ModTime()) {
		return bucketSyncFileFingerprint{}, errBucketSyncSourceChanged
	}
	return fingerprint, nil
}

func renderBucketSyncRestoreVerification(w io.Writer, report bucketSyncRestoreVerification) error {
	if len(report.Entries) == 0 {
		_, err := fmt.Fprintln(w, "No downloads in this plan.")
		return err
	}
	table := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "STATUS\tKEY\tPATH\tRESTORE_STATUS\tDETAIL")
	for _, entry := range report.Entries {
		_, _ = fmt.Fprintf(table, "%s\t%q\t%q\t%s\t%q\n", entry.Status, entry.Key, entry.Path, entry.RestoreStatus, entry.Detail)
	}
	return table.Flush()
}
