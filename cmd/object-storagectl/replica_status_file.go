package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"
	"golang.org/x/sys/unix"
)

const (
	defaultReplicaStatusMaxAge = 2 * time.Minute
	replicaStatusWriteInterval = time.Second
	replicaStatusMaxBytes      = 256 << 10
	replicaStatusStarting      = "starting"
	replicaStatusFollowing     = "following"
	replicaStatusRetrying      = "retrying"
	replicaStatusFailed        = "failed"
	replicaStatusStopped       = "stopped"
)

type replicaStatusSnapshot struct {
	Version                     int                        `json:"version"`
	State                       string                     `json:"state"`
	UpdatedAt                   time.Time                  `json:"updated_at"`
	LastSuccessfulSourceCheckAt *time.Time                 `json:"last_successful_source_check_at,omitempty"`
	Progress                    *replicationFollowProgress `json:"progress,omitempty"`
	Error                       string                     `json:"error,omitempty"`
}

func (s replicaStatusSnapshot) sourceCheckTime() time.Time {
	if s.LastSuccessfulSourceCheckAt == nil || s.LastSuccessfulSourceCheckAt.After(s.UpdatedAt) {
		return time.Time{}
	}
	return *s.LastSuccessfulSourceCheckAt
}

type replicaStatusReport struct {
	replicaStatusSnapshot
	Stale            bool `json:"stale"`
	SourceCheckStale bool `json:"source_check_stale"`
}

type replicaStatusPublisher struct {
	path           string
	lock           *flock.Flock
	snapshot       replicaStatusSnapshot
	nextAttempt    time.Time
	lastScrubError string
}

func openReplicaStatusPublisher(path, directory, scrubDir string) (*replicaStatusPublisher, error) {
	if path == "" {
		return nil, nil
	}
	path, err := resolveReplicaStatusPath(path, directory, scrubDir)
	if err != nil {
		return nil, err
	}
	lock := flock.New(path+".lock", flock.SetPermissions(0o600),
		flock.SetFlag(unix.O_RDWR|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC))
	locked, err := lock.TryLock()
	if err != nil {
		_ = lock.Close()
		return nil, fmt.Errorf("object-storagectl: cannot lock replica status file %q: %w", path, err)
	}
	if !locked {
		_ = lock.Close()
		return nil, fmt.Errorf("object-storagectl: replica status file %q already has a writer", path)
	}
	if _, err := readReplicaStatusSnapshot(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		_ = lock.Close()
		return nil, fmt.Errorf("object-storagectl: existing replica status file: %w", err)
	}
	status := &replicaStatusPublisher{path: path, lock: lock, snapshot: replicaStatusSnapshot{
		Version: 1, State: replicaStatusStarting, UpdatedAt: time.Now().UTC(),
	}}
	if err := writeReplicaStatusSnapshot(path, status.snapshot); err != nil {
		_ = lock.Close()
		return nil, fmt.Errorf("object-storagectl: publish initial replica status: %w", err)
	}
	return status, nil
}

func resolveReplicaStatusPath(path, directory, scrubDir string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return "", err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode().Perm()&0o022 != 0 {
		return "", errors.New("object-storagectl: status file parent must be a directory writable only by its owner")
	}
	path = filepath.Join(dir, filepath.Base(abs))

	dataRoot, err := filepath.Abs(directory)
	if err != nil {
		return "", err
	}
	dataRoot, err = filepath.EvalSymlinks(dataRoot)
	if err != nil {
		return "", err
	}
	if scrubDir == "" {
		scrubDir = dataRoot + ".replica-scrub"
	}
	scrubRoot, err := filepath.Abs(scrubDir)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(scrubRoot); err == nil {
		scrubRoot = resolved
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	for _, root := range []string{dataRoot, scrubRoot} {
		inside, err := replicaStatusPathInside(path, root)
		if err != nil {
			return "", err
		}
		if inside {
			return "", errors.New("object-storagectl: status file must be outside the follower and scrub state directories")
		}
	}
	return path, nil
}

func replicaStatusPathInside(path, root string) (bool, error) {
	relative, err := filepath.Rel(root, path)
	if err != nil || filepath.IsLocal(relative) {
		return err == nil, err
	}
	protected, err := os.Stat(root)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// Compare directory identities as well as path spellings for aliases such
	// as case variants on a case-insensitive filesystem.
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		info, err := os.Stat(dir)
		if err != nil {
			return false, err
		}
		if os.SameFile(info, protected) {
			return true, nil
		}
		if dir == filepath.Dir(dir) {
			return false, nil
		}
	}
}

func (p *replicaStatusPublisher) observe(progress replicationFollowProgress) {
	if p == nil {
		return
	}
	p.snapshot.Progress = &progress
	if !progress.SourceCheckedAt.IsZero() {
		p.snapshot.LastSuccessfulSourceCheckAt = &progress.SourceCheckedAt
	}
	if progress.Error == "" {
		p.publish(replicaStatusFollowing, nil)
	}
}

func (p *replicaStatusPublisher) publish(state string, cause error) {
	if p == nil {
		return
	}
	now := time.Now()
	var scrubError string
	if p.snapshot.Progress != nil && p.snapshot.Progress.Scrub != nil {
		scrubError = p.snapshot.Progress.Scrub.Error
	}
	if p.snapshot.State == state && p.lastScrubError == scrubError && now.Before(p.nextAttempt) {
		return
	}
	p.snapshot.State, p.snapshot.UpdatedAt, p.snapshot.Error = state, now.UTC(), ""
	if cause != nil {
		p.snapshot.Error = cause.Error()
	}
	p.lastScrubError, p.nextAttempt = scrubError, now.Add(replicaStatusWriteInterval)
	if err := writeReplicaStatusSnapshot(p.path, p.snapshot); err != nil {
		slog.Warn("replica status update failed", "path", p.path, "error", err)
	}
}

func (p *replicaStatusPublisher) finish(cause error) {
	if p == nil {
		return
	}
	defer func() { _ = p.lock.Close() }()
	if cause != nil {
		p.publish(replicaStatusFailed, cause)
		return
	}
	p.publish(replicaStatusStopped, nil)
}

func writeReplicaStatusSnapshot(path string, snapshot replicaStatusSnapshot) error {
	body, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	if len(body) > replicaStatusMaxBytes {
		return errors.New("replica status snapshot exceeds the size limit")
	}
	return writeReplicaFileAtomic(path, ".replica-status-*", 0o600, body)
}

func writeReplicaFileAtomic(path, pattern string, mode os.FileMode, body []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(path), pattern)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temp.Name()) }()
	_, err = temp.Write(body)
	if err == nil && mode != 0o600 {
		err = temp.Chmod(mode)
	}
	if err == nil {
		err = temp.Sync()
	}
	if err := errors.Join(err, temp.Close()); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

func readReplicaStatusSnapshot(path string) (replicaStatusSnapshot, error) {
	var snapshot replicaStatusSnapshot
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return snapshot, &os.PathError{Op: "open replica status", Path: path, Err: err}
	}
	file := os.NewFile(uintptr(fd), path)
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return snapshot, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() > replicaStatusMaxBytes {
		return snapshot, errors.New("replica status must be a bounded, private regular file")
	}
	body, err := io.ReadAll(io.LimitReader(file, replicaStatusMaxBytes+1))
	if err != nil {
		return snapshot, err
	}
	if len(body) > replicaStatusMaxBytes {
		return snapshot, errors.New("replica status snapshot exceeds the size limit")
	}
	if err := json.Unmarshal(body, &snapshot); err != nil {
		return snapshot, err
	}
	if snapshot.Version != 1 || snapshot.UpdatedAt.IsZero() {
		return snapshot, errors.New("invalid replica status snapshot")
	}
	switch snapshot.State {
	case replicaStatusStarting, replicaStatusRetrying, replicaStatusFailed, replicaStatusStopped:
	case replicaStatusFollowing:
		if snapshot.Progress == nil || snapshot.LastSuccessfulSourceCheckAt == nil {
			return snapshot, errors.New("following status is missing source progress")
		}
	default:
		return snapshot, errors.New("invalid replica status state")
	}
	return snapshot, nil
}

func reportReplicaStatusFile(path string, maxAge time.Duration, output io.Writer) error {
	snapshot, err := readReplicaStatusSnapshot(path)
	if err != nil {
		return err
	}
	now := time.Now()
	sourceCheck := snapshot.sourceCheckTime()
	report := replicaStatusReport{replicaStatusSnapshot: snapshot,
		Stale:            snapshot.UpdatedAt.After(now) || now.Sub(snapshot.UpdatedAt) > maxAge,
		SourceCheckStale: sourceCheck.IsZero() || now.Sub(sourceCheck) > maxAge,
	}
	switch {
	case report.Stale:
		err = errors.New("replica status snapshot is stale")
	case report.State != replicaStatusFollowing:
		err = fmt.Errorf("replica worker state is %s", report.State)
	case report.SourceCheckStale:
		err = errors.New("replica status source check is stale")
	}
	return errors.Join(err, json.NewEncoder(output).Encode(report))
}
