package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/s3backup"
)

type bucketBackupGuard struct {
	Revision string `json:"revision"`
	Owner    string `json:"owner,omitempty"`
	Action   string `json:"action,omitempty"`
}

func bucketBackupGuardKey(name string) string {
	return bucketBackupPolicyKey(name) + "guard.json"
}

func acquireBucketBackupGuard(ctx context.Context, target bucketBackupPolicyStore, name, action string) (bucketBackupGuard, error) {
	key := bucketBackupGuardKey(name)
	current, etag, err := readBucketBackupRecord[bucketBackupGuard](ctx, target, key, bucketBackupPolicyRecordMax)
	if err != nil && !errors.Is(err, s3backup.ErrMissing) {
		return bucketBackupGuard{}, err
	}
	if err == nil && !validBucketBackupGuard(current) {
		return bucketBackupGuard{}, errors.New("invalid policy guard")
	}
	if current.Owner != "" {
		return bucketBackupGuard{}, fmt.Errorf("backup policy is busy with %s (guard owner %s)", current.Action, current.Owner)
	}
	owner := uuid.NewString()
	next := bucketBackupGuard{Revision: owner, Owner: owner, Action: action}
	return next, replaceBucketBackupGuard(ctx, target, key, etag, next)
}

func validBucketBackupGuard(guard bucketBackupGuard) bool {
	if !validBucketUploadID(guard.Revision) {
		return false
	}
	if guard.Owner == "" {
		return guard.Action == ""
	}
	return guard.Owner == guard.Revision && (guard.Action == "backup" || guard.Action == "cleanup")
}

func replaceBucketBackupGuard(ctx context.Context, target bucketBackupPolicyStore, key, etag string, desired bucketBackupGuard) error {
	data, err := json.Marshal(desired)
	if err != nil {
		return err
	}
	var putErr error
	if etag == "" {
		putErr = target.Put(ctx, key, bytes.NewReader(data), int64(len(data)))
	} else {
		putErr = target.Replace(ctx, key, etag, bytes.NewReader(data), int64(len(data)))
	}
	current, _, err := readBucketBackupRecord[bucketBackupGuard](ctx, target, key, bucketBackupPolicyRecordMax)
	if err == nil && current == desired {
		return nil
	}
	// Once a successful release is acknowledged, another worker may
	// already hold the free guard by the time we read it back.
	if desired.Owner == "" && putErr == nil {
		return nil
	}
	if current.Owner != "" {
		err = errors.Join(err, fmt.Errorf("guard is held by %s", current.Owner))
	}
	return fmt.Errorf("could not confirm backup guard update for revision %s: %w",
		desired.Revision, errors.Join(putErr, err, errors.New("guard revision was not observed")))
}

func releaseBucketBackupGuard(ctx context.Context, target bucketBackupPolicyStore, name, owner string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	key := bucketBackupGuardKey(name)
	current, etag, err := readBucketBackupRecord[bucketBackupGuard](ctx, target, key, bucketBackupPolicyRecordMax)
	if err != nil {
		return err
	}
	if !validBucketBackupGuard(current) || current.Owner != owner {
		return errors.New("backup guard owner changed")
	}
	if etag == "" {
		return errors.New("backup guard has no revision ETag")
	}
	return replaceBucketBackupGuard(ctx, target, key, etag, bucketBackupGuard{Revision: uuid.NewString()})
}
