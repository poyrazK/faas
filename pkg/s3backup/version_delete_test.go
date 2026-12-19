package s3backup

import (
	"context"
	"os"
	"testing"
	"time"
)

const backupVersionProbePrefix = "gregale-backup-qualification/"

// TestLiveBackupVersionDelete qualifies the S3 transport used by offsite
// backups against a dedicated bucket. The same checks run against a local
// fixture in TestBackupVersionDeleteQualification.
func TestLiveBackupVersionDelete(t *testing.T) {
	if os.Getenv("GREGALE_BACKUP_TEST_VERSION_DELETE") != "1" {
		t.Skip("set GREGALE_BACKUP_TEST_VERSION_DELETE=1 to qualify a disposable versioned S3 bucket")
	}
	for _, name := range []string{"GREGALE_BACKUP_TEST_ENDPOINT", "GREGALE_BACKUP_TEST_REGION",
		"GREGALE_BACKUP_TEST_DESTINATION", "GREGALE_BACKUP_TEST_ACCESS_KEY_ID", "GREGALE_BACKUP_TEST_SECRET_ACCESS_KEY"} {
		if os.Getenv(name) == "" {
			t.Fatalf("%s is required for backup version deletion qualification", name)
		}
	}
	target, err := NewTarget(os.Getenv("GREGALE_BACKUP_TEST_ENDPOINT"), os.Getenv("GREGALE_BACKUP_TEST_REGION"),
		os.Getenv("GREGALE_BACKUP_TEST_DESTINATION"), os.Getenv("GREGALE_BACKUP_TEST_ACCESS_KEY_ID"),
		os.Getenv("GREGALE_BACKUP_TEST_SECRET_ACCESS_KEY"), os.Getenv("GREGALE_BACKUP_TEST_SESSION_TOKEN"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	probe := newBackupVersionProbe(t, target)
	if err := probe.seed(ctx); err != nil {
		t.Fatalf("seed probe object %q: %v", probe.key, err)
	}
	if err := probe.deleteVersion(ctx, probe.older); err != nil {
		t.Fatalf("delete exact version of %q: %v", probe.key, err)
	}
	if err := probe.verifyDeletion(ctx); err != nil {
		t.Fatalf("qualify exact-version deletion of %q: %v", probe.key, err)
	}
}

func newBackupVersionProbe(t *testing.T, target *Target) *backupVersionProbe {
	t.Helper()
	probe := makeBackupVersionProbe(target, backupVersionProbePrefix)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := probe.cleanup(ctx); err != nil {
			t.Errorf("clean up probe object %q: %v", probe.key, err)
		}
	})
	return probe
}
