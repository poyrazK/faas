package main

// Local hashes kept between syncs (ADR-20261218140941 amendment 6): a sync
// reads only the files whose size, times or inode changed since the last one.
// They decide what a sync plans, not what it overwrites: a pull hashes each
// file it replaces again.

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/wsync"
)

const (
	sandboxSyncHashesExt = ".hashes"
	// sandboxSyncHashesKeep is how long a directory's hashes outlast its
	// last sync.
	sandboxSyncHashesKeep = 14 * 24 * time.Hour
)

// sandboxSyncHashesPath is one local directory's hash file, whatever
// sandboxes it syncs with; "" when there is nowhere to keep one.
func sandboxSyncHashesPath(localDir string) string {
	dir, err := sandboxSyncStateDir()
	if err != nil {
		return ""
	}
	sum := sha256.Sum256([]byte(localDir))
	return filepath.Join(dir, hex.EncodeToString(sum[:16])+sandboxSyncHashesExt)
}

func openSandboxSyncHashes(localDir string) *wsync.FileCache {
	return wsync.OpenFileCache(sandboxSyncHashesPath(localDir))
}

// saveSandboxSyncHashes is best effort: without the file the next sync reads
// every file again. It also removes the hashes of directories not synced
// lately.
func saveSandboxSyncHashes(localDir string, hashes *wsync.FileCache) {
	path := sandboxSyncHashesPath(localDir)
	if path == "" || hashes.Save() != nil {
		return
	}
	now := time.Now()
	_ = os.Chtimes(path, now, now)
	entries, _ := os.ReadDir(filepath.Dir(path))
	for _, e := range entries {
		if info, err := e.Info(); err == nil && strings.HasSuffix(e.Name(), sandboxSyncHashesExt) && now.Sub(info.ModTime()) > sandboxSyncHashesKeep {
			_ = os.Remove(filepath.Join(filepath.Dir(path), e.Name()))
		}
	}
}
