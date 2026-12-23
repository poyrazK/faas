package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/s3replication"
)

func TestPublishRecoveryReadReportRejectsExpiredEarlierLink(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recovery.json")
	const url = "https://example.com/sensitive-link"
	now := time.Now()
	download := func(key string, expiry time.Time) s3replication.ReplicaRecoveryDownload {
		return s3replication.ReplicaRecoveryDownload{Key: key, ObjectRecoverySignedRequest: api.ObjectRecoverySignedRequest{
			ObjectSignedRequest: api.ObjectSignedRequest{URL: url, ExpiresAt: expiry},
		}}
	}
	report := s3replication.ReplicaRecoveryReadReport{Downloads: []s3replication.ReplicaRecoveryDownload{
		download("reports/first", now.Add(-time.Second)),
		download("reports/second", now.Add(time.Minute)),
	}}

	if err := publishRecoveryReadReport(path, report); err == nil || !strings.Contains(err.Error(), "reports/first") || strings.Contains(err.Error(), url) {
		t.Fatalf("expected an expiry error without the signed URL, got %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired recovery report reached the output path: %v", err)
	}
	report.Downloads[0].ExpiresAt = now.Add(time.Minute)
	if err := publishRecoveryReadReport(path, report); err != nil {
		t.Fatal(err)
	}
}
