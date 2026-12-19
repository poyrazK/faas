package main_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/s3backup"
)

func cleanupBackupLifecycle(t *testing.T, target *s3backup.Target, prefixes []string) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	complete := true
	for _, prefix := range prefixes {
		versions, err := listBackupLifecycleVersions(ctx, target, prefix)
		if err != nil {
			t.Errorf("list test versions to clean up under %q: %v", prefix, err)
			complete = false
			continue
		}
		for _, version := range versions {
			if version.DeleteMarker || !s3backup.ValidVersionID(version.VersionID) {
				continue // The qualification probe owns marker cleanup.
			}
			if err := target.DeleteVersion(ctx, version.Key, version.VersionID); err != nil {
				t.Errorf("clean test key %q version %q: %v", version.Key, version.VersionID, err)
				complete = false
			}
		}
		remaining, err := listBackupLifecycleVersions(ctx, target, prefix)
		if err != nil || len(remaining) != 0 {
			t.Errorf("test namespace %q has remaining versions: %+v (%v)", prefix, remaining, err)
			complete = false
		}
	}
	return complete
}

func listBackupLifecycleVersions(ctx context.Context, target *s3backup.Target, prefix string) ([]s3backup.ListedObjectVersion, error) {
	var versions []s3backup.ListedObjectVersion
	var cursor s3backup.VersionCursor
	seen := make(map[s3backup.VersionCursor]bool)
	for range 256 {
		page, err := target.ListVersions(ctx, prefix, "", cursor)
		if err != nil {
			return nil, err
		}
		versions = append(versions, page.Objects...)
		if page.Next.Key == "" {
			return versions, nil
		}
		if seen[page.Next] {
			return nil, fmt.Errorf("version listing repeated cursor for %q", prefix)
		}
		cursor = page.Next
		seen[cursor] = true
	}
	return nil, fmt.Errorf("version listing exceeded 256 pages for %q", prefix)
}
