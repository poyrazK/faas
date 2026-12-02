// Package pgbackup reads the non-sensitive state the control plane's
// root-owned PostgreSQL backup jobs publish under /var/lib/faas/backup-state
// (docs/runbooks/PostgresBackup.md).
package pgbackup

import (
	"os"
	"strings"
)

// Encryption values for apid_pg_backup_offhost_encrypted.
const (
	EncryptionUnknown   = -1.0
	EncryptionPlaintext = 0.0
	EncryptionEncrypted = 1.0
)

// ReadEncryptionMarker maps the basebackup push's encryption marker to
// EncryptionEncrypted or EncryptionPlaintext. A missing or unrecognised
// marker is EncryptionUnknown: no push has recorded what leaves the host, for
// example because the push is disabled or refused.
func ReadEncryptionMarker(path string) float64 {
	raw, err := os.ReadFile(path)
	if err != nil {
		return EncryptionUnknown
	}
	switch strings.TrimSpace(string(raw)) {
	case "encrypted":
		return EncryptionEncrypted
	case "plaintext":
		return EncryptionPlaintext
	default:
		return EncryptionUnknown
	}
}
