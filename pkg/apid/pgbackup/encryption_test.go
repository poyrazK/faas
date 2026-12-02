package pgbackup_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/pgbackup"
)

func TestReadEncryptionMarker(t *testing.T) {
	dir := t.TempDir()
	for name, tc := range map[string]struct {
		content *string
		want    float64
	}{
		"encrypted": {content: ptr("encrypted\n"), want: pgbackup.EncryptionEncrypted},
		"plaintext": {content: ptr("plaintext\n"), want: pgbackup.EncryptionPlaintext},
		"garbage":   {content: ptr("maybe"), want: pgbackup.EncryptionUnknown},
		"empty":     {content: ptr(""), want: pgbackup.EncryptionUnknown},
		"missing":   {content: nil, want: pgbackup.EncryptionUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, name)
			if tc.content != nil {
				if err := os.WriteFile(path, []byte(*tc.content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if got := pgbackup.ReadEncryptionMarker(path); got != tc.want {
				t.Fatalf("ReadEncryptionMarker(%s) = %v, want %v", name, got, tc.want)
			}
		})
	}
}

func ptr(s string) *string { return &s }
