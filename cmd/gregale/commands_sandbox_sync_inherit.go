package main

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// inheritSandboxSyncBase answers the record a session never synced with this
// directory starts from, and the session it belongs to (ADR-20261218140941
// amendment 13). A fork, or a session started from a checkpoint, holds its
// source's files: compared with the source's last sync, an edit made in it is
// an edit, not a conflict. Without a source synced here the record is empty.
func inheritSandboxSyncBase(ctx context.Context, client *Client, session api.Sandbox, localDir, rel string, listed sandboxManifest) (sandboxSyncBase, string) {
	bases := map[string]sandboxSyncBase{}
	up := func(id string) (wsync.Source, bool) {
		if id == session.ID && session.ForkedFrom == "" && session.CheckpointID == "" {
			return wsync.Source{}, false
		}
		sent := time.Now()
		sb, date, err := client.GetSandboxAt(ctx, id)
		if err != nil {
			return wsync.Source{}, false
		}
		offset := wsync.ClockOffset(sent, time.Now(), date)
		if sb.ForkedFrom != "" {
			return wsync.Source{ID: sb.ForkedFrom, At: sb.CreatedAt.Add(-offset)}, true
		}
		if sb.CheckpointID == "" {
			return wsync.Source{}, false
		}
		cp, err := client.GetSandboxCheckpoint(ctx, sb.CheckpointID)
		return wsync.Source{ID: cp.SourceSandboxID, At: cp.CreatedAt.Add(-offset)}, err == nil
	}
	from, exact, ok := wsync.InheritedFrom(session.ID, up, func(id string) (time.Time, bool) {
		_, b := loadSandboxSyncBase(id, localDir, rel)
		bases[id] = b
		if b.SyncedAt == 0 {
			return time.Time{}, b.SandboxID != ""
		}
		return time.UnixMilli(b.SyncedAt), true
	})
	if !ok {
		return sandboxSyncBase{}, ""
	}
	base := bases[from]
	if !exact {
		base.Entries = sortedEntries(wsync.InheritIndex(wsync.NewIndex(base.Entries), wsync.NewIndex(listed.entries)))
		base.Dirs, base.GitHead = wsync.InheritDirs(base.Dirs, listed.dirs), ""
	}
	return base, from
}
