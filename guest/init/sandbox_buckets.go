package main

// ADR-20261231182920 §4: a session's buckets are folders, each served by a
// process of its own, so one that fails or stalls does not hold up PID 1.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// sandboxBucketsBootRelativePath is sandbox-buckets.json, which vmmd stages
// when a cold boot runs template commands before buckets_mount.
const sandboxBucketsBootRelativePath = "etc/faas/sandbox-buckets.json"

// bucketMountHelperArg0 is the helper's argv[0].
const bucketMountHelperArg0 = "gregale-bucket-mount"

// bucketMounts are a session's running helpers.
type bucketMounts struct {
	// reap is the runner's: PID 1 has one wait4. Set before any folder.
	reap    func(pid int) <-chan sandboxExit
	mu      sync.Mutex
	mounted []sandboxproto.BucketMount
	helpers []*bucketHelper
	// bootErr is why bucketsAtBoot failed; buckets_mount answers it.
	bootErr error
}

// bucketsMount answers buckets_mount: it mounts the folders, or refreshes the
// ones a restored session still has.
func (s *sandboxServer) bucketsMount(req sandboxproto.Request) (any, error) {
	b := &s.buckets
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case b.bootErr != nil:
		return nil, b.bootErr
	case b.mounted != nil && subset(req.BucketMounts, b.mounted):
		// A bucket deleted during the pause is not in the list any more. Its
		// folder stays, and every read of it is refused.
		var wg sync.WaitGroup
		for _, h := range b.helpers {
			wg.Go(h.refresh)
		}
		wg.Wait()
		return struct{}{}, nil
	case b.mounted != nil:
		return nil, sandboxError(sandboxproto.CodeStartFailed, "the session has other bucket folders")
	}
	for _, m := range req.BucketMounts {
		h, err := startBucketHelper(m, b.reap, s.log)
		if err != nil {
			return nil, sandboxError(sandboxproto.CodeStartFailed, "bucket folder %s: %v", m.MountPath, err)
		}
		b.helpers = append(b.helpers, h)
	}
	b.mounted = req.BucketMounts
	return struct{}{}, nil
}

func subset(some, all []sandboxproto.BucketMount) bool {
	return !slices.ContainsFunc(some, func(m sandboxproto.BucketMount) bool { return !slices.Contains(all, m) })
}

// bucketsAtBoot mounts the folders of sandbox-buckets.json before a cold
// boot's commands and removes the file, as privateAtBoot does for names.
func (s *sandboxServer) bucketsAtBoot(root string) bool {
	err := s.bucketsFromFile(root)
	if err == nil {
		return true
	}
	s.log.Warn("sandbox: bucket folders at boot; the template's commands do not run", "err", err)
	var ge *sandboxproto.GuestError
	if !errors.As(err, &ge) {
		err = sandboxError(sandboxproto.CodeStartFailed, "%v", err)
	}
	s.buckets.mu.Lock()
	s.buckets.bootErr = err
	s.buckets.mu.Unlock()
	return false
}

func (s *sandboxServer) bucketsFromFile(root string) error {
	path := filepath.Join(root, sandboxBucketsBootRelativePath)
	data, err := os.ReadFile(path) //nolint:forbidigo // the platform-staged file
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil { //nolint:forbidigo // the platform-staged file
		return err
	}
	req := sandboxproto.Request{Op: sandboxproto.OpBucketsMount}
	if err := json.Unmarshal(data, &req.BucketMounts); err != nil {
		return fmt.Errorf("decode %s: %w", sandboxBucketsBootRelativePath, err)
	}
	if err := req.Validate(); err != nil {
		return fmt.Errorf("%s: %w", sandboxBucketsBootRelativePath, err)
	}
	_, err = s.bucketsMount(req)
	return err
}
