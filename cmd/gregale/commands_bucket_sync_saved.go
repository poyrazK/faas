package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
)

const bucketSyncPlanVersion = 1
const bucketSyncVerifiedPlanVersion = 2
const bucketSyncPullPlanVersion = 3
const bucketSyncVerifiedPullPlanVersion = 4
const bucketSyncHistoricalPullPlanVersion = 5

var errBucketSyncSourceChanged = errors.New("source differs from the saved plan")

func saveBucketSyncPlan(ctx context.Context, base, path string, plan *bucketSyncPlan) error {
	endpoint, err := validateConfigAPIBase(base)
	if err != nil {
		return err
	}
	if plan.Direction == "pull" {
		plan.Version, plan.APIBase = bucketSyncPullPlanVersion, endpoint
		for _, entry := range plan.Entries {
			if entry.Local != nil {
				plan.Version = bucketSyncVerifiedPullPlanVersion
				break
			}
		}
		if !plan.AsOf.IsZero() {
			plan.Version = bucketSyncHistoricalPullPlanVersion
		}
		if err := validateSavedBucketSyncPlan(*plan); err != nil {
			return err
		}
		return writeNewPrivateJSONFile(path, plan)
	}
	root, err := openBucketSyncRoot(plan.Directory)
	if err != nil {
		return err
	}
	defer closeBucketResource(root)
	plan.Version, plan.APIBase = bucketSyncPlanVersion, endpoint
	for _, entry := range plan.Entries {
		if entry.Action != "would_upload" && entry.Action != "would_replace" {
			continue
		}
		if entry.Local.SizeBytes > api.MaxObjectUploadBytes {
			return fmt.Errorf("file %q exceeds the maximum object size", entry.Local.Path)
		}
		if entry.Verification != nil {
			continue // Verification already captured the exact source fingerprint.
		}
		hash, err := copyBucketSyncSource(ctx, root, *entry.Local, io.Discard)
		if err != nil {
			return fmt.Errorf("fingerprint %q: %w", entry.Local.Path, err)
		}
		entry.Local.SHA256 = hash
	}
	for _, entry := range plan.Entries {
		if entry.Verification != nil {
			plan.Version = bucketSyncVerifiedPlanVersion
			break
		}
	}
	return writeNewPrivateJSONFile(path, plan)
}

func readSavedBucketSyncPlan(path string) (bucketSyncPlan, string, error) {
	return readSavedBucketSyncPlanAt(path, "")
}

func readSavedBucketSyncPlanAt(path, directory string) (bucketSyncPlan, string, error) {
	var plan bucketSyncPlan
	file, err := openCustomerFile(path)
	if err != nil {
		return plan, "", err
	}
	defer closeBucketResource(file)
	hash := sha256.New()
	decoder := json.NewDecoder(io.TeeReader(file, hash))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&plan); err != nil {
		return plan, "", fmt.Errorf("decode plan: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return plan, "", errors.New("plan file must contain exactly one JSON object")
	}
	// A receipt binds the original plan bytes even when the destination is
	// relocated or its original directory syntax belongs to another platform.
	if directory != "" && plan.Direction == "pull" {
		plan.Directory = directory
	}
	if err := validateSavedBucketSyncPlan(plan); err != nil {
		return plan, "", err
	}
	return plan, hex.EncodeToString(hash.Sum(nil)), nil
}

func validateSavedBucketSyncPlan(plan bucketSyncPlan) error {
	pull := (plan.Version == bucketSyncPullPlanVersion || plan.Version == bucketSyncVerifiedPullPlanVersion || plan.Version == bucketSyncHistoricalPullPlanVersion) && plan.Direction == "pull"
	push := (plan.Version == bucketSyncPlanVersion || plan.Version == bucketSyncVerifiedPlanVersion) && plan.Direction == ""
	if !push && !pull {
		return errors.New("create an applicable plan with bucket sync plan --out")
	}
	if (plan.Version == bucketSyncHistoricalPullPlanVersion) != !plan.AsOf.IsZero() {
		return errors.New("saved restore cutoff does not match the plan version")
	}
	if endpoint, err := validateConfigAPIBase(plan.APIBase); err != nil || endpoint != plan.APIBase {
		return errors.New("invalid saved plan API endpoint")
	}
	if !api.ValidAppSlug(plan.App) || !validBucketUploadID(plan.Bucket) ||
		!filepath.IsAbs(plan.Directory) || filepath.Clean(plan.Directory) != plan.Directory ||
		plan.Prefix != "" && (!strings.HasSuffix(plan.Prefix, "/") || !objectstorage.ValidRequestKey(plan.Prefix)) || plan.Entries == nil {
		return errors.New("invalid saved sync plan source or destination")
	}
	keys := make(map[string]struct{}, len(plan.Entries))
	for _, entry := range plan.Entries {
		if _, exists := keys[entry.Key]; exists {
			return fmt.Errorf("duplicate key %q in saved plan", entry.Key)
		}
		keys[entry.Key] = struct{}{}
		if plan.AsOf.IsZero() && entry.Remote != nil &&
			(entry.Remote.VersionID != "" || !entry.Remote.LastModified.IsZero() || entry.Remote.DeleteMarker) {
			return fmt.Errorf("invalid saved entry %q: retained revisions require an as-of pull plan", entry.Key)
		}
		if pull {
			if plan.Version == bucketSyncPullPlanVersion && (entry.Local != nil || entry.Verification != nil) {
				return fmt.Errorf("invalid saved entry %q: comparison requires a version 4 pull plan", entry.Key)
			}
			if err := validateBucketSyncPullEntry(plan.Prefix, plan.AsOf, entry); err != nil {
				return fmt.Errorf("invalid saved entry %q: %w", entry.Key, err)
			}
			continue
		}
		if entry.Verification != nil && plan.Version != bucketSyncVerifiedPlanVersion {
			return fmt.Errorf("invalid saved entry %q: verification requires a version 2 plan", entry.Key)
		}
		if err := validateBucketSyncEntry(plan.Prefix, entry); err != nil {
			return fmt.Errorf("invalid saved entry %q: %w", entry.Key, err)
		}
	}
	if pull {
		collisions := bucketSyncPullCollisions(plan.Entries)
		for _, entry := range plan.Entries {
			if entry.Action == "would_download" && collisions[entry.Path] {
				return fmt.Errorf("saved download path %q conflicts with another path", entry.Path)
			}
		}
	}
	return nil
}

func validateBucketSyncEntry(prefix string, entry bucketSyncEntry) error {
	if entry.Key == "" || !strings.HasPrefix(entry.Key, prefix) || entry.Remote != nil && entry.Remote.SizeBytes < 0 ||
		entry.Path != "" || entry.Reason != "" {
		return errors.New("key or destination metadata is invalid")
	}
	if entry.Local == nil {
		if entry.Action == "remote_only" && entry.Remote != nil && entry.Verification == nil {
			return nil
		}
		return errors.New("source file is required for this action")
	}
	path := entry.Local.Path
	if _, err := filepath.Localize(path); err != nil || path == "." || !fs.ValidPath(path) || entry.Key != prefix+path ||
		!objectstorage.ValidRequestKey(entry.Key) || entry.Local.SizeBytes < 0 {
		return errors.New("source path, size or mapped object key is invalid")
	}
	if entry.Verification != nil {
		return validateBucketSyncVerification(entry, "would_replace")
	}
	wantAction := "would_upload"
	if entry.Remote != nil {
		wantAction = "would_replace"
		if entry.Local.SizeBytes == entry.Remote.SizeBytes {
			wantAction = "needs_verification"
		}
	}
	if entry.Action != wantAction {
		return errors.New("action differs from the recorded source and destination")
	}
	if wantAction != "needs_verification" && (entry.Local.SizeBytes > api.MaxObjectUploadBytes || !validBucketFileHash(entry.Local.SHA256)) {
		return errors.New("upload size or SHA-256 is invalid")
	}
	return nil
}

func validateBucketSyncPullEntry(prefix string, asOf time.Time, entry bucketSyncEntry) error {
	if entry.Key == "" || !strings.HasPrefix(entry.Key, prefix) || entry.Remote == nil || entry.Remote.SizeBytes < 0 ||
		entry.Path != bucketSyncPullPath(prefix, entry.Key) {
		return errors.New("invalid source metadata or mapped local path")
	}
	if !asOf.IsZero() && (!validBucketImmutableVersion(entry.Remote.VersionID) ||
		entry.Remote.LastModified.IsZero() || entry.Remote.LastModified.After(asOf)) {
		return errors.New("invalid retained revision at the cutoff")
	}
	if entry.Remote.DeleteMarker {
		if entry.Action == "deleted_at_cutoff" && entry.Local == nil && entry.Verification == nil && entry.Reason == "" &&
			entry.Remote.SizeBytes == 0 && entry.Remote.ETag == "" {
			return nil
		}
		return errors.New("invalid delete marker in saved restore plan")
	}
	if entry.Local != nil {
		if entry.Path == "" || entry.Local.Path != entry.Path || entry.Local.SizeBytes < 0 {
			return errors.New("invalid inspected local file")
		}
		if entry.Verification != nil {
			if entry.Reason != "" {
				return errors.New("invalid reason for a checksum comparison")
			}
			return validateBucketSyncVerification(entry, "differs")
		}
		action := "needs_verification"
		if entry.Local.SizeBytes != entry.Remote.SizeBytes {
			action = "differs"
		}
		if entry.Local.SHA256 != "" || entry.Action != action {
			return errors.New("action differs from the recorded file sizes")
		}
		return nil
	}
	if entry.Verification != nil {
		return errors.New("checksum comparison requires an inspected local file")
	}
	switch entry.Action {
	case "would_download":
		if entry.Path != "" && entry.Reason == "" && validBucketSyncPullObject(entry.Remote) {
			return nil
		}
	case "already_present":
		if entry.Path != "" && entry.Reason == "" {
			return nil
		}
	case "blocked":
		if entry.Reason != "" {
			return nil
		}
	}
	return errors.New("invalid pull action")
}

func openBucketSyncRoot(directory string) (*os.Root, error) {
	before, err := os.Lstat(directory)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() {
		return nil, fmt.Errorf("sync source %q must be a real directory", directory)
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(before, opened) {
		_ = root.Close()
		return nil, fmt.Errorf("sync source %q changed during inspection", directory)
	}
	return root, nil
}

func copyBucketSyncSource(ctx context.Context, root *os.Root, local bucketSyncLocalFile, dest io.Writer) (string, error) {
	return readBucketSyncSource(ctx, root, local, func(r io.Reader) error {
		_, err := io.Copy(dest, r)
		return err
	})
}

func openBucketSyncSource(root *os.Root, local bucketSyncLocalFile) (*os.File, error) {
	path, err := filepath.Localize(local.Path)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(path, string(filepath.Separator))
	parent := root
	for _, name := range parts[:len(parts)-1] {
		next, err := openArtifactTaskDirectory(parent, name)
		if parent != root {
			_ = parent.Close()
		}
		if err != nil {
			return nil, errBucketSyncSourceChanged
		}
		parent = next
	}
	if parent != root {
		defer closeBucketResource(parent)
	}
	name := parts[len(parts)-1]
	before, err := parent.Lstat(name)
	if err != nil || !before.Mode().IsRegular() || before.Size() != local.SizeBytes {
		return nil, errBucketSyncSourceChanged
	}
	file, err := parent.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open source: %w", err)
	}
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(before, opened) || opened.Size() != local.SizeBytes {
		_ = file.Close()
		return nil, errBucketSyncSourceChanged
	}
	return file, nil
}

func readBucketSyncSource(ctx context.Context, root *os.Root, local bucketSyncLocalFile, read func(io.Reader) error) (string, error) {
	file, err := openBucketSyncSource(root, local)
	if err != nil {
		return "", err
	}
	defer closeBucketResource(file)
	hash := sha256.New()
	source := bucketContextReader{ctx: ctx, r: file}
	bounded := &io.LimitedReader{R: source, N: local.SizeBytes}
	if err := read(io.TeeReader(bounded, hash)); err != nil {
		return "", err
	}
	if bounded.N != 0 {
		return "", errBucketSyncSourceChanged
	}
	// Check for growth without staging bytes beyond the planned file size.
	extra, err := io.Copy(io.Discard, io.LimitReader(source, 1))
	if err != nil {
		return "", err
	}
	checksum := hex.EncodeToString(hash.Sum(nil))
	if extra != 0 || local.SHA256 != "" && checksum != local.SHA256 {
		return "", errBucketSyncSourceChanged
	}
	return checksum, nil
}
