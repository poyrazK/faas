package state_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestMemStoreObjectMultipartRetryListingAndDue(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	m := state.NewMemStore()
	m.SetClockForTest(func() time.Time { return now })
	bucket, _ := seedAccounting(t, m)
	account, app, bucketID := bucket.AccountID, bucket.AppID, bucket.ID
	reserve := func(id, key, token string) {
		t.Helper()
		if _, err := m.ReserveObjectMultipartUpload(ctx, state.ObjectMultipartUpload{
			ID: id, AccountID: account, AppID: app, BucketID: bucketID, Key: key, ExpiresAt: now.Add(2 * time.Hour),
		}, 10); err != nil {
			t.Fatal(err)
		}
		if _, err := m.ClaimObjectMultipartUpload(ctx, account, app, bucketID, id, token, state.ObjectMultipartInitiating, nil, false); err != nil {
			t.Fatal(err)
		}
	}
	reserve("upload-1", "one.bin", "lease-1")
	reserve("upload-2", "two.bin", "other")
	if err := m.ActivateObjectMultipartUpload(ctx, "upload-2", "other", "other-native"); err != nil {
		t.Fatal(err)
	}

	if err := m.RetryObjectMultipartUpload(ctx, "upload-1", "lease-1", "provider-timeout", time.Second); err != nil {
		t.Fatalf("RetryObjectMultipartUpload: %v", err)
	}
	updated, err := m.GetObjectMultipartUpload(ctx, account, app, bucketID, "upload-1")
	if err != nil {
		t.Fatal(err)
	}
	if updated.LeaseToken != "" || updated.LastErrorCode != "provider-timeout" || !updated.RetryAt.After(now) {
		t.Fatalf("retried upload = %#v", updated)
	}
	if err := m.RetryObjectMultipartUpload(ctx, "upload-1", "", "provider-timeout", time.Second); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("empty lease token error = %v", err)
	}
	if err := m.RetryObjectMultipartUpload(ctx, "upload-1", "lease-1", "", time.Second); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("empty retry code error = %v", err)
	}

	listed, next, err := m.ListObjectMultipartUploads(ctx, account, app, bucketID, 1, "")
	if err != nil || len(listed) != 1 || listed[0].ID != "upload-1" || next != "upload-1" {
		t.Fatalf("ListObjectMultipartUploads = %#v, next=%q, err=%v", listed, next, err)
	}
	if _, _, err := m.ListObjectMultipartUploads(ctx, account, app, bucketID, 0, ""); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("invalid list limit error = %v", err)
	}
	if got, _, err := m.ListObjectMultipartUploads(ctx, account, app, bucketID, 10, "upload-1"); err != nil || len(got) != 1 || got[0].ID != "upload-2" {
		t.Fatalf("cursor-filtered list = %#v, err=%v", got, err)
	}
	firstFailure := now
	assertFailure := func(code string, due int64) {
		t.Helper()
		backlog, err := m.ObjectMultipartRecoveryBacklog(ctx, false)
		stats := backlog[bucket.BackendID]
		want := state.ObjectMultipartRecoveryFailure{FirstFailedAt: firstFailure, Operation: state.ObjectMultipartInitiating, ErrorCode: code}
		if err != nil || stats.DueUploads != due || stats.OldestFailure != want {
			t.Fatalf("recovery backlog = %+v, %v, want %d due and failure %+v", backlog, err, due, want)
		}
	}
	assertFailure("provider-timeout", 0)
	now = now.Add(2 * time.Second)
	assertFailure("provider-timeout", 1)
	due, err := m.DueObjectMultipartUploads(ctx, 10)
	if err != nil || len(due) != 1 || due[0].ID != "upload-1" {
		t.Fatalf("DueObjectMultipartUploads = %#v, err=%v", due, err)
	}
	if _, err := m.DueObjectMultipartUploads(ctx, 0); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("invalid due limit error = %v", err)
	}

	if _, err := m.ClaimObjectMultipartUpload(ctx, account, app, bucketID, "upload-1", "lease-2", state.ObjectMultipartInitiating, nil, true); err != nil {
		t.Fatal(err)
	}
	assertFailure("provider-timeout", 0)
	if err := m.RetryObjectMultipartUpload(ctx, "upload-1", "lease-2", "configuration", time.Hour); err != nil {
		t.Fatal(err)
	}
	assertFailure("configuration", 0)
	now = now.Add(time.Hour)
	if _, err := m.ClaimObjectMultipartUpload(ctx, account, app, bucketID, "upload-1", "lease-3", state.ObjectMultipartInitiating, nil, true); err != nil {
		t.Fatal(err)
	}
	if err := m.ActivateObjectMultipartUpload(ctx, "upload-1", "lease-3", "native"); err != nil {
		t.Fatal(err)
	}
	backlog, err := m.ObjectMultipartRecoveryBacklog(ctx, false)
	if err != nil || len(backlog) != 0 {
		t.Fatalf("resolved failure remained in the backlog: %+v, %v", backlog, err)
	}
}
