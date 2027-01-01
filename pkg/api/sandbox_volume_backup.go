package api

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ParseSandboxVolumeBackupSec reads FAAS_SANDBOX_VOLUME_BACKUP_SEC, which
// agentd (workspace volumes) and vmmd (named volumes) both take: empty is
// SandboxVolumeBackupSec, and nothing is longer.
func ParseSandboxVolumeBackupSec(v string) (time.Duration, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Duration(SandboxVolumeBackupSec) * time.Second, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < SandboxVolumeBackupMinSec || n > SandboxVolumeBackupSec {
		return 0, fmt.Errorf("FAAS_SANDBOX_VOLUME_BACKUP_SEC must be %d-%d, got %q", SandboxVolumeBackupMinSec, SandboxVolumeBackupSec, v)
	}
	return time.Duration(n) * time.Second, nil
}
