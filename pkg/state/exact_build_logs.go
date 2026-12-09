package state

import (
	"context"
	"fmt"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// Serialize build-log appends for each deployment before allocating a
// sequence. Otherwise a later append can commit first and leave a forward
// reader past the earlier, still uncommitted row.
const appendDeploymentBuildLogSQL = `
	with locked as materialized (
	  select id from deployments where id=$1 for no key update
	)
	insert into deployment_logs (deployment_id, stream, line)
	select id, 'build', $2 from locked
	returning seq`

// ExactBuildLogStore returns build lines newest first. Deployment log rows
// have no build ID, so the read must reject deployments with multiple builds.
// ErrNotFound means the retained rows cannot be attributed to the requested build.
type ExactBuildLogStore interface {
	ReadExactBuildLogs(ctx context.Context, deploymentID, buildID string, beforeSeq int64, limit int) ([]LogEntry, error)
}

func (s *PgStore) ReadExactBuildLogs(ctx context.Context, deploymentID, buildID string, beforeSeq int64, limit int) ([]LogEntry, error) {
	rows, err := sqlc.New().ReadExactBuildLogs(ctx, s.pool, sqlc.ReadExactBuildLogsParams{
		DeploymentID: mustPgUUID(deploymentID), BuildID: mustPgUUID(buildID),
		BeforeSeq: beforeSeq, MaxRows: int32(clampLogLimit(limit)),
	})
	if err != nil {
		return nil, fmt.Errorf("read exact build log snapshot: %w", err)
	}
	if len(rows) == 0 {
		return nil, ErrNotFound
	}
	out := make([]LogEntry, 0, len(rows))
	for _, row := range rows {
		// The left join distinguishes a confirmed build without logs from
		// a build whose logs cannot be attributed.
		if row.Seq == 0 {
			break
		}
		out = append(out, LogEntry{DeploymentID: deploymentID, Seq: row.Seq, Stream: "build", Line: row.Line, WrittenAt: row.WrittenAt.Time})
	}
	return out, nil
}

func (m *MemStore) ReadExactBuildLogs(_ context.Context, deploymentID, buildID string, beforeSeq int64, limit int) ([]LogEntry, error) {
	limit = clampLogLimit(limit)
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.exactBuildLogSourceLocked(deploymentID, buildID) {
		return nil, ErrNotFound
	}
	logs := m.deploymentLogs[deploymentID]
	out := make([]LogEntry, 0, min(limit, len(logs)))
	for i := len(logs) - 1; i >= 0 && len(out) < limit; i-- {
		entry := logs[i]
		if entry.Stream == "build" && (beforeSeq == 0 || entry.Seq < beforeSeq) {
			out = append(out, entry)
		}
	}
	return out, nil
}

// ExactBuildLogAfterStore returns the oldest build lines after an exclusive
// cursor. Just like the excerpt, it only attributes a single-build deployment.
type ExactBuildLogAfterStore interface {
	ReadExactBuildLogsAfter(ctx context.Context, deploymentID, buildID string, afterSeq int64, limit int) ([]LogEntry, error)
}

func (s *PgStore) ReadExactBuildLogsAfter(ctx context.Context, deploymentID, buildID string, afterSeq int64, limit int) ([]LogEntry, error) {
	rows, err := s.pool.Query(ctx, `
		select coalesce(l.seq, 0), coalesce(l.line, ''), coalesce(l.written_at, 'epoch'::timestamptz)
		from builds b
		left join lateral (
		  select seq, line, written_at
		  from deployment_logs
		  where deployment_id=b.deployment_id and stream='build' and seq>$3
		  order by seq asc limit $4
		) l on true
		where b.deployment_id=$1 and b.id=$2
		  and not exists (
		    select 1 from builds other where other.deployment_id=b.deployment_id and other.id<>b.id
		  )
		order by l.seq asc`, deploymentID, buildID, afterSeq, clampLogLimit(limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LogEntry
	for rows.Next() {
		entry := LogEntry{DeploymentID: deploymentID, Stream: "build"}
		if err := rows.Scan(&entry.Seq, &entry.Line, &entry.WrittenAt); err != nil {
			return nil, err
		}
		if entry.Seq == 0 {
			return []LogEntry{}, nil
		}
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, ErrNotFound
	}
	return out, nil
}

func (m *MemStore) ReadExactBuildLogsAfter(_ context.Context, deploymentID, buildID string, afterSeq int64, limit int) ([]LogEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.exactBuildLogSourceLocked(deploymentID, buildID) {
		return nil, ErrNotFound
	}
	limit = clampLogLimit(limit)
	out := make([]LogEntry, 0, limit)
	for _, entry := range m.deploymentLogs[deploymentID] {
		if entry.Stream == "build" && entry.Seq > afterSeq {
			out = append(out, entry)
			if len(out) == limit {
				break
			}
		}
	}
	return out, nil
}

func (m *MemStore) exactBuildLogSourceLocked(deploymentID, buildID string) bool {
	build, found := m.builds[buildID]
	if !found || build.DeploymentID != deploymentID {
		return false
	}
	for id, other := range m.builds {
		if id != buildID && other.DeploymentID == deploymentID {
			return false
		}
	}
	return true
}
