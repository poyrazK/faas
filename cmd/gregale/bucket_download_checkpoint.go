package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	bucketDownloadCheckpointVersion   = 1
	downloadCheckpointRecord          = "checkpoint.json"
	downloadCheckpointTemporary       = "checkpoint.tmp"
	downloadCheckpointData            = "data"
	downloadCheckpointProgress        = "completed-parts"
	downloadCheckpointPartial         = "partial-parts.json"
	downloadCheckpointPartialTemp     = "partial-parts.tmp"
	downloadCheckpointDestination     = "destination.json"
	downloadCheckpointDestinationTemp = "destination.tmp"
	bucketDownloadStatePrefix         = ".gregale-download-"
)

type bucketDownloadIdentity struct {
	APIBase     string `json:"api_base"`
	App         string `json:"app"`
	Bucket      string `json:"bucket"`
	Key         string `json:"key"`
	VersionID   string `json:"version_id,omitempty"`
	Destination string `json:"destination"`
}

type bucketDownloadCheckpoint struct {
	Version  int                    `json:"version"`
	Identity bucketDownloadIdentity `json:"identity"`
	Plan     bucketDownloadPlan     `json:"plan"`
}

func resumeBucketDownload(ctx context.Context, client bucketTransferClient, o bucketTransferOptions) (bucketTransferResult, error) {
	base, err := validateConfigAPIBase(client.BaseURL())
	if err != nil {
		return bucketTransferResult{}, errors.New("invalid download checkpoint API endpoint")
	}
	dir, name := filepath.Split(o.path)
	if name == "" || name == "." || name == ".." {
		return bucketTransferResult{}, errors.New("download destination must name a file")
	}
	if dir == "" {
		dir = "."
	}
	parent, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return bucketTransferResult{}, err
	}
	parent, err = filepath.Abs(parent)
	if err != nil {
		return bucketTransferResult{}, err
	}
	destination := filepath.Join(parent, name)
	root, lock, statePath, savedDestination, err := openBucketDownloadCheckpoint(ctx, parent, name, o.force)
	if err != nil {
		return bucketTransferResult{}, err
	}
	defer func() {
		_ = root.Close()
		_ = lock.Close()
	}()
	existing, err := os.Lstat(destination)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return bucketTransferResult{}, err
	}
	// A competing process may have created the directory just before we
	// locked it. Ensure the parent entry survives before saving parts.
	if err := syncBucketDownloadParent(parent); err != nil {
		return bucketTransferResult{}, err
	}
	identity := bucketDownloadIdentity{APIBase: base, App: o.app, Bucket: o.bucket, Key: o.key, VersionID: o.versionID, Destination: savedDestination}
	plan, published, err := prepareBucketDownloadCheckpoint(ctx, client, o, root, identity, existing)
	if err != nil {
		return bucketTransferResult{}, fmt.Errorf("download checkpoint %q: %w", statePath, err)
	}
	if !published {
		if err := resumeBucketDownloadData(ctx, client, o, root, destination, existing, plan); err != nil {
			return bucketTransferResult{}, fmt.Errorf("download checkpoint %q: %w", statePath, err)
		}
	}

	result := bucketTransferResult{Key: o.key, Path: o.path, Bytes: plan.Size, ETag: plan.ETag, VersionID: o.versionID, Status: "completed"}
	if err := syncBucketDownloadParent(parent); err != nil {
		return result, fmt.Errorf("sync completed download directory: %w", err)
	}
	for _, name := range []string{downloadCheckpointData, downloadCheckpointRecord, downloadCheckpointProgress, downloadCheckpointPartial, downloadCheckpointPartialTemp, downloadCheckpointDestination, downloadCheckpointDestinationTemp} {
		if err := root.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return result, fmt.Errorf("clean completed download checkpoint: %w", err)
		}
	}
	if err := os.Remove(statePath); err != nil {
		return result, fmt.Errorf("remove completed download checkpoint directory: %w", err)
	}
	return result, nil
}

func bucketDownloadCheckpointName(destination string) string {
	digest := sha256.Sum256([]byte(destination))
	return bucketDownloadStatePrefix + hex.EncodeToString(digest[:])
}

func openBucketDownloadCheckpoint(ctx context.Context, parent, name string, force bool) (*os.Root, *os.File, string, string, error) {
	// Serialize checkpoint selection and registration on the parent inode.
	// Only the selected checkpoint stays locked during the transfer.
	parentRoot, err := os.OpenRoot(parent)
	if err != nil {
		return nil, nil, "", "", err
	}
	defer closeBucketResource(parentRoot)
	dir, err := parentRoot.Open(".")
	if err != nil {
		return nil, nil, "", "", err
	}
	defer closeBucketResource(dir)
	for {
		err = syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			return nil, nil, "", "", fmt.Errorf("lock download destination directory: %w", err)
		}
		if err := waitBucketTransfer(ctx, 10*time.Millisecond); err != nil {
			return nil, nil, "", "", err
		}
	}

	destination := filepath.Join(parent, name)
	savedDestination, err := findBucketDownloadCheckpoint(dir, destination)
	if err != nil {
		return nil, nil, "", "", err
	}
	statePath := filepath.Join(parent, bucketDownloadCheckpointName(savedDestination))
	existing, err := os.Lstat(destination)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, "", "", err
	}
	root, lock, err := lockBucketDownloadDirectory(statePath, existing == nil || force)
	if err != nil {
		return nil, nil, "", "", err
	}
	if err := registerBucketDownloadDestination(root, savedDestination); err != nil {
		_ = root.Close()
		_ = lock.Close()
		return nil, nil, "", "", err
	}
	return root, lock, statePath, savedDestination, nil
}

func findBucketDownloadCheckpoint(dir *os.File, destination string) (string, error) {
	parent, name := dir.Name(), filepath.Base(destination)
	parentInfo, err := dir.Stat()
	if err != nil {
		return "", err
	}
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return "", err
	}
	var probe, matched string
	for _, entry := range entries {
		suffix, ok := strings.CutPrefix(entry.Name(), bucketDownloadStatePrefix)
		if !ok || len(suffix) != sha256.Size*2 || !entry.IsDir() {
			continue
		}
		saved := readBucketDownloadDestination(filepath.Join(parent, entry.Name()))
		if saved == "" || bucketDownloadCheckpointName(saved) != entry.Name() {
			continue
		}
		if savedParent := filepath.Dir(saved); savedParent != parent {
			info, err := os.Stat(savedParent)
			if err != nil || !os.SameFile(parentInfo, info) {
				continue
			}
		}
		if savedName := filepath.Base(saved); savedName != name {
			// Have the destination filesystem compare the two names, including
			// case and Unicode aliases, without creating the output itself.
			if probe == "" {
				probe, err = os.MkdirTemp(parent, ".gregale-name-")
				if err != nil {
					return "", err
				}
				defer func() { _ = os.RemoveAll(probe) }()
				if err := os.Mkdir(filepath.Join(probe, name), 0700); err != nil {
					return "", err
				}
			}
			if _, err := os.Lstat(filepath.Join(probe, savedName)); errors.Is(err, os.ErrNotExist) {
				continue
			} else if err != nil {
				return "", err
			}
		}
		if matched != "" {
			return "", errors.New("multiple download checkpoints match the destination")
		}
		matched = saved
	}
	if matched == "" {
		matched = destination
	}
	return matched, nil
}

func readBucketDownloadDestination(path string) string {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || checkPrivateStateDir(path, info) != nil {
		return ""
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return ""
	}
	defer closeBucketResource(root)
	file, err := openBucketDownloadStateFile(root, downloadCheckpointDestination, os.O_RDONLY)
	if err == nil {
		defer closeBucketResource(file)
		var destination string
		decoder := json.NewDecoder(io.LimitReader(file, api.MaxObjectMultipartCheckpointBytes))
		if decoder.Decode(&destination) == nil && errors.Is(decoder.Decode(new(any)), io.EOF) &&
			filepath.IsAbs(destination) && bucketDownloadCheckpointName(destination) == filepath.Base(path) {
			return destination
		}
	}
	// Recover the name from the checkpoint when the marker is missing or
	// invalid. Read the identity even if the plan needs to be rejected.
	file, err = openBucketDownloadStateFile(root, downloadCheckpointRecord, os.O_RDONLY)
	if err != nil {
		return ""
	}
	defer closeBucketResource(file)
	decoder := json.NewDecoder(io.LimitReader(file, api.MaxObjectMultipartCheckpointBytes))
	if start, err := decoder.Token(); err != nil || start != json.Delim('{') {
		return ""
	}
	for decoder.More() {
		field, err := decoder.Token()
		if err != nil {
			return ""
		}
		if field == "identity" {
			var identity bucketDownloadIdentity
			if decoder.Decode(&identity) == nil && filepath.IsAbs(identity.Destination) {
				return identity.Destination
			}
			return ""
		}
		if err := decoder.Decode(new(json.RawMessage)); err != nil {
			return ""
		}
	}
	return ""
}

func registerBucketDownloadDestination(root *os.Root, destination string) error {
	if _, err := root.Lstat(downloadCheckpointDestination); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := root.Remove(downloadCheckpointDestinationTemp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return writeBucketDownloadState(root, downloadCheckpointDestinationTemp, downloadCheckpointDestination, destination)
}

func lockBucketDownloadDirectory(path string, create bool) (*os.Root, *os.File, error) {
	if create {
		err := os.Mkdir(path, 0700)
		if err != nil && !errors.Is(err, os.ErrExist) {
			return nil, nil, err
		}
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) && !create {
		return nil, nil, errBucketDownloadDestinationExists
	}
	if err != nil {
		return nil, nil, err
	}
	if !info.IsDir() {
		return nil, nil, fmt.Errorf("download checkpoint must be a private directory: %q", path)
	}
	if err := checkPrivateStateDir(path, info); err != nil {
		return nil, nil, err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, nil, err
	}
	lock, err := root.Open(".")
	if err != nil {
		_ = root.Close()
		return nil, nil, err
	}
	if err := lockDownloadCheckpoint(path, lock, info); err != nil {
		_ = lock.Close()
		_ = root.Close()
		return nil, nil, err
	}
	return root, lock, nil
}

func lockDownloadCheckpoint(path string, lock *os.File, expected os.FileInfo) error {
	// Pin the directory inode so all callers share the lock until publication
	// and cleanup, even if their CLI state directories differ.
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return errors.New("object download checkpoint is locked by another Gregale process")
		}
		return fmt.Errorf("lock object download checkpoint: %w", err)
	}
	opened, err := lock.Stat()
	if err != nil {
		return err
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(expected, opened) || !os.SameFile(opened, current) {
		return errors.New("download checkpoint directory changed while opening it")
	}
	return nil
}

func prepareBucketDownloadCheckpoint(ctx context.Context, client bucketTransferClient, o bucketTransferOptions, root *os.Root, identity bucketDownloadIdentity, existing os.FileInfo) (bucketDownloadPlan, bool, error) {
	cp, err := readBucketDownloadCheckpoint(root)
	fresh := errors.Is(err, os.ErrNotExist)
	if err != nil && !fresh {
		return bucketDownloadPlan{}, false, err
	}
	if fresh && existing != nil && !o.force {
		return bucketDownloadPlan{}, false, errBucketDownloadDestinationExists
	}
	if !fresh {
		if cp.Identity != identity {
			return bucketDownloadPlan{}, false, errors.New("saved download belongs to a different source or destination")
		}
		published, err := publishedBucketDownloadMatchesCheckpoint(ctx, root, identity.Destination, existing, cp.Plan)
		if err != nil || published {
			return cp.Plan, published, err
		}
	}
	plan, err := planBucketDownload(ctx, client, o, cp.Plan.ETag)
	if err != nil {
		return bucketDownloadPlan{}, false, err
	}
	if !fresh {
		if !plan.matchesLayout(cp.Plan.Size, cp.Plan.Manifest) {
			return bucketDownloadPlan{}, false, errors.New("the object's multipart layout changed since the download was saved")
		}
		return plan, false, nil
	}
	if _, err := root.Lstat(downloadCheckpointData); !errors.Is(err, os.ErrNotExist) {
		return bucketDownloadPlan{}, false, errors.New("staged download has no matching checkpoint")
	}
	// A crash during setup or cleanup can leave these files without a record.
	for _, name := range []string{downloadCheckpointTemporary, downloadCheckpointProgress, downloadCheckpointPartial, downloadCheckpointPartialTemp} {
		info, err := root.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			return bucketDownloadPlan{}, false, errors.New("unexpected file in download checkpoint directory")
		}
		if err := root.Remove(name); err != nil {
			return bucketDownloadPlan{}, false, err
		}
	}
	cp = bucketDownloadCheckpoint{Version: bucketDownloadCheckpointVersion, Identity: identity, Plan: plan}
	return plan, false, writeBucketDownloadCheckpoint(root, cp)
}

func readBucketDownloadCheckpoint(root *os.Root) (bucketDownloadCheckpoint, error) {
	var cp bucketDownloadCheckpoint
	file, err := openBucketDownloadStateFile(root, downloadCheckpointRecord, os.O_RDONLY)
	if err != nil {
		return cp, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || info.Size() > api.MaxObjectMultipartCheckpointBytes {
		return cp, errors.New("download checkpoint exceeds its size limit")
	}
	decoder := json.NewDecoder(io.LimitReader(file, api.MaxObjectMultipartCheckpointBytes+1))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cp); err != nil {
		return cp, fmt.Errorf("decode download checkpoint: %w", err)
	}
	etagCheck := api.ObjectSignRequest{Method: "GET", IfMatch: cp.Plan.ETag, ChecksumMode: "ENABLED"}
	if !errors.Is(decoder.Decode(new(any)), io.EOF) || cp.Version != bucketDownloadCheckpointVersion ||
		cp.Identity.VersionID != "" && !validBucketImmutableVersion(cp.Identity.VersionID) ||
		!etagCheck.ValidSignedChecksumRead() || cp.Plan.Size > api.MaxObjectUploadBytes || !validBucketDownloadManifest(cp.Plan.Manifest, cp.Plan.Size) {
		return cp, errors.New("invalid download checkpoint")
	}
	return cp, nil
}

func writeBucketDownloadCheckpoint(root *os.Root, cp bucketDownloadCheckpoint) error {
	return writeBucketDownloadState(root, downloadCheckpointTemporary, downloadCheckpointRecord, cp)
}

func writeBucketDownloadState(root *os.Root, temporary, name string, record any) error {
	data, err := json.Marshal(record)
	if err != nil || len(data) > api.MaxObjectMultipartCheckpointBytes {
		return errors.New("invalid download checkpoint size")
	}
	file, err := openBucketDownloadStateFile(root, temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return err
	}
	defer func() {
		_ = file.Close()
		_ = root.Remove(temporary)
	}()
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := root.Rename(temporary, name); err != nil {
		return err
	}
	return syncPrivateReceiptDirectory(root)
}

func openBucketDownloadStateFile(root *os.Root, name string, mode int) (*os.File, error) {
	file, err := root.OpenFile(name, mode|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		_ = file.Close()
		return nil, fmt.Errorf("download checkpoint file %q must be private and regular", name)
	}
	return file, nil
}

// closeBucketResource releases a handle after all checked I/O is finished.
// Use it only for deferred cleanup, after any writes have been committed.
func closeBucketResource(resource io.Closer) {
	_ = resource.Close()
}

func syncBucketDownloadParent(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return syncPrivateReceiptDirectory(root)
}
