package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"

	"github.com/gofrs/flock"
)

const bucketSyncCheckpointVersion = 1
const bucketSyncCheckpointMaxBytes = 64 << 10

type bucketSyncCheckpoint struct {
	Version              int    `json:"version"`
	PlanSHA256           string `json:"plan_sha256"`
	ReceiptRepairSHA256  string `json:"receipt_repair_sha256,omitempty"`
	ReviewApplySHA256    string `json:"review_apply_sha256,omitempty"`
	ReviewRollbackSHA256 string `json:"review_rollback_sha256,omitempty"`
}

type bucketSyncEntryCheckpoint struct {
	Result           bucketSyncApplyResult `json:"result"`
	Transfer         string                `json:"transfer,omitempty"`
	PullStage        string                `json:"pull_stage,omitempty"`
	PullReplacement  string                `json:"pull_replacement,omitempty"`
	PullSHA256       string                `json:"pull_sha256,omitempty"`
	PullRepairSHA256 string                `json:"pull_repair_sha256,omitempty"`
	PullParts        *bucketSyncPullParts  `json:"pull_parts,omitempty"`
}

func openBucketSyncCheckpoint(planSHA256, receiptRepairSHA256 string, resume bool) (string, *flock.Flock, error) {
	if !validBucketFileHash(planSHA256) {
		return "", nil, errors.New("invalid sync plan digest")
	}
	run := bucketSyncCheckpoint{Version: bucketSyncCheckpointVersion, PlanSHA256: planSHA256, ReceiptRepairSHA256: receiptRepairSHA256}
	key := planSHA256
	if receiptRepairSHA256 != "" {
		if !validBucketFileHash(receiptRepairSHA256) {
			return "", nil, errors.New("invalid sync receipt repair digest")
		}
		key = "receipt-" + receiptRepairSHA256
	}
	return openBucketSyncRunCheckpoint(key, run, resume)
}

func openBucketSyncRunCheckpoint(key string, run bucketSyncCheckpoint, resume bool) (string, *flock.Flock, error) {
	home, _, err := gregaleStateHome()
	if err != nil {
		return "", nil, err
	}
	dir := bucketSyncCheckpointDirectory(home, key)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", nil, fmt.Errorf("create bucket sync checkpoint directory: %w", err)
	}
	if err := checkBucketSyncCheckpointDirectories(dir); err != nil {
		return "", nil, err
	}

	path := filepath.Join(dir, "run.json")
	lock, err := lockBucketCheckpoint(path, "bucket sync")
	if err != nil {
		return "", nil, err
	}
	if err := startBucketSyncCheckpoint(path, run, resume); err != nil {
		_ = lock.Close()
		return "", nil, err
	}
	return dir, lock, nil
}

func bucketSyncCheckpointDirectory(home, key string) string {
	return filepath.Join(home, "gregale", "object-sync", key)
}

func checkBucketSyncCheckpointDirectories(dir string) error {
	for _, path := range []string{filepath.Dir(dir), dir} {
		if err := checkBucketSyncCheckpointDirectory(path); err != nil {
			return err
		}
	}
	return nil
}

func checkBucketSyncCheckpointDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("inspect bucket sync checkpoint directory: %w", err)
	}
	if !info.IsDir() {
		return errors.New("invalid bucket sync checkpoint directory")
	}
	return checkPrivateStateDir(path, info)
}

// Verify locates committed checkpoints without probing for write access,
// creating state directories, or opening the apply lock file.
func findBucketSyncCheckpoint(planSHA256 string) (string, error) {
	if !validBucketFileHash(planSHA256) {
		return "", errors.New("invalid sync plan digest")
	}
	return findBucketSyncRunCheckpoint(planSHA256, bucketSyncCheckpoint{Version: bucketSyncCheckpointVersion, PlanSHA256: planSHA256})
}

func findBucketSyncRunCheckpoint(key string, run bucketSyncCheckpoint) (string, error) {
	if home := os.Getenv("XDG_STATE_HOME"); home != "" {
		return findBucketSyncRunCheckpointInDir(bucketSyncCheckpointDirectory(home, key), run)
	}
	var primaryErr error
	if home, err := os.UserConfigDir(); err == nil {
		dir, err := findBucketSyncRunCheckpointInDir(bucketSyncCheckpointDirectory(home, key), run)
		if dir != "" || err != nil && !errors.Is(err, os.ErrPermission) {
			return dir, err
		}
		primaryErr = err
	}
	home := tempStateHomePath()
	if err := checkBucketSyncCheckpointDirectory(home); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", primaryErr
		}
		return "", err
	}
	dir, err := findBucketSyncRunCheckpointInDir(bucketSyncCheckpointDirectory(home, key), run)
	if dir == "" && err == nil {
		return "", primaryErr
	}
	return dir, err
}

func findBucketSyncRunCheckpointInDir(dir string, run bucketSyncCheckpoint) (string, error) {
	err := checkBucketSyncCheckpointDirectories(dir)
	if err == nil {
		err = readBucketSyncRunCheckpoint(filepath.Join(dir, "run.json"), run)
	}
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return dir, nil
}

func startBucketSyncCheckpoint(path string, run bucketSyncCheckpoint, resume bool) error {
	err := readBucketSyncRunCheckpoint(path, run)
	if errors.Is(err, os.ErrNotExist) {
		if resume {
			if run.ReviewRollbackSHA256 != "" {
				return errors.New("no rollback checkpoint for this review and these directories")
			}
			if run.ReviewApplySHA256 != "" {
				return errors.New("no checkpoint for this review and backup directory")
			}
			return errors.New("no checkpoint for this saved plan in the current Gregale state directory")
		}
		return writeBucketSyncCheckpoint(path, run)
	}
	if err != nil {
		return err
	}
	if !resume {
		if run.ReviewRollbackSHA256 != "" {
			return errors.New("this review already has a rollback checkpoint. Rerun gregale bucket sync recovery rollback with --resume")
		}
		if run.ReviewApplySHA256 != "" {
			return errors.New("this review already has a checkpoint. Rerun gregale bucket sync recovery apply with --resume")
		}
		return errors.New("this plan already has a checkpoint. Rerun bucket sync apply with --resume")
	}
	return nil
}

func readBucketSyncRunCheckpoint(path string, run bucketSyncCheckpoint) error {
	var saved bucketSyncCheckpoint
	if err := readBucketSyncCheckpoint(path, &saved); err != nil {
		return err
	}
	if saved != run {
		return errors.New("bucket sync checkpoint does not match the saved plan")
	}
	return nil
}

func bucketSyncEntryCheckpointPath(dir string, index int) string {
	return filepath.Join(dir, strconv.Itoa(index)+".json")
}

func loadBucketSyncEntryCheckpoint(path string, entry bucketSyncEntry) (bucketSyncEntryCheckpoint, error) {
	var saved bucketSyncEntryCheckpoint
	if err := readBucketSyncCheckpoint(path, &saved); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return bucketSyncEntryCheckpoint{}, nil
		}
		return bucketSyncEntryCheckpoint{}, err
	}
	if saved.Result.Key != entry.Key || saved.Result.Action != entry.Action {
		return bucketSyncEntryCheckpoint{}, errors.New("bucket sync checkpoint entry does not match the saved plan")
	}
	if entry.Action == "would_download" {
		return saved, validateBucketSyncPullCheckpoint(saved, entry)
	}
	if saved.PullStage != "" || saved.PullReplacement != "" || saved.PullSHA256 != "" || saved.PullRepairSHA256 != "" || saved.PullParts != nil || saved.Result.Path != "" {
		return bucketSyncEntryCheckpoint{}, errors.New("invalid pull data in an upload checkpoint")
	}
	switch saved.Transfer {
	case "multipart":
		if !validBucketUploadID(saved.Result.UploadID) {
			return bucketSyncEntryCheckpoint{}, errors.New("invalid multipart session in bucket sync checkpoint")
		}
	case "", "single":
	default:
		return bucketSyncEntryCheckpoint{}, errors.New("invalid transfer kind in bucket sync checkpoint")
	}
	switch saved.Result.Status {
	case "completed":
		if saved.Transfer == "" || saved.Result.ETag == "" {
			return bucketSyncEntryCheckpoint{}, errors.New("invalid completion in bucket sync checkpoint")
		}
	case "conflict", "pending", "failed", "source_changed", bucketSyncStagingBudgetExceeded:
	default:
		return bucketSyncEntryCheckpoint{}, errors.New("invalid outcome in bucket sync checkpoint")
	}
	return saved, nil
}

func readBucketSyncCheckpoint(path string, out any) error {
	return readBucketSyncCheckpointLimit(path, out, bucketSyncCheckpointMaxBytes)
}

func readBucketSyncCheckpointLimit(path string, out any, limit int64) error {
	file, err := openCustomerFile(path)
	if err != nil {
		return fmt.Errorf("open bucket sync checkpoint: %w", err)
	}
	defer closeBucketResource(file)
	info, err := file.Stat()
	if err != nil || info.Size() > limit || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return errors.New("bucket sync checkpoint must be private and bounded")
	}
	decoder := json.NewDecoder(io.LimitReader(file, limit+1))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return fmt.Errorf("decode bucket sync checkpoint: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("bucket sync checkpoint contains trailing data")
	}
	return nil
}

func writeBucketSyncCheckpoint(path string, state any) error {
	return writeBucketSyncCheckpointLimit(path, state, bucketSyncCheckpointMaxBytes)
}

func writeBucketSyncCheckpointLimit(path string, state any, limit int64) error {
	data, err := json.Marshal(state)
	if err != nil {
		return fmt.Errorf("encode bucket sync checkpoint: %w", err)
	}
	if int64(len(data))+1 > limit {
		return errors.New("bucket sync checkpoint exceeds its size limit")
	}
	return persistBucketCheckpoint(path, "bucket sync", data)
}
