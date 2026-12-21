package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestBucketSyncRestoreReceiptRequiresExactDownloadCoverage(t *testing.T) {
	digest := strings.Repeat("a", 64)
	fingerprint := strings.Repeat("b", 64)
	plan := bucketSyncPlan{Entries: []bucketSyncEntry{
		{Path: "a", Action: "would_download", Remote: &bucketSyncRemoteObject{SizeBytes: 5}},
		{Path: "nested/b", Action: "would_download", Remote: &bucketSyncRemoteObject{SizeBytes: 0}},
		{Path: "skip", Action: "already_present"},
	}}
	a := bucketSyncLocalFile{Path: "a", SizeBytes: 5, SHA256: fingerprint}
	b := bucketSyncLocalFile{Path: "nested/b", SizeBytes: 0, SHA256: fingerprint}
	extra := bucketSyncLocalFile{Path: "skip", SizeBytes: 2, SHA256: fingerprint}
	badSize := b
	badSize.SizeBytes = 1
	badHash := a
	badHash.SHA256 = "invalid"
	for _, tc := range []struct {
		name, detail string
		files        []bucketSyncLocalFile
	}{
		{name: "complete", files: []bucketSyncLocalFile{b, a}},
		{name: "incomplete", files: []bucketSyncLocalFile{a}, detail: "missing restore receipt entry"},
		{name: "duplicate", files: []bucketSyncLocalFile{a, b, a}, detail: "duplicate restore receipt path"},
		{name: "extra", files: []bucketSyncLocalFile{a, b, extra}, detail: "paths outside the saved downloads"},
		{name: "size", files: []bucketSyncLocalFile{a, badSize}, detail: "invalid or missing restore receipt entry"},
		{name: "checksum", files: []bucketSyncLocalFile{badHash, b}, detail: "invalid or missing restore receipt entry"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "restore.receipt.json")
			receipt := bucketSyncRestoreReceipt{Version: bucketSyncRestoreReceiptVersion, PlanSHA256: digest, Files: tc.files}
			if err := writeNewPrivateJSONFile(path, receipt); err != nil {
				t.Fatal(err)
			}
			checksums, err := readBucketSyncRestoreReceipt(path, plan, digest)
			if tc.detail != "" {
				if err == nil || !strings.Contains(err.Error(), tc.detail) {
					t.Fatalf("read receipt error %v, want %q", err, tc.detail)
				}
				return
			}
			if err != nil || len(checksums) != 2 || checksums[a.Path] != fingerprint || checksums[b.Path] != fingerprint {
				t.Fatalf("unexpected receipt checksums %v (%v)", checksums, err)
			}
		})
	}
}
