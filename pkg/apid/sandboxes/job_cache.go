package sandboxes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type sandboxJobCacheStore interface {
	LookupSandboxJobCache(context.Context, string, string) (string, error)
}

// A restore gets its own leased transition. Imports only install into a new
// directory. If a worker disappears after import, repeating it cannot replace
// source files. No command can start until every directory has been considered.
func (h *Handler) restoreJobCache(ctx context.Context, job *agentstore.SandboxJob, token string) bool {
	index := len(job.Progress.Cache)
	for _, c := range job.Request.Cache {
		if index >= len(c.Paths) {
			index -= len(c.Paths)
			continue
		}
		start := h.now()
		narrow, cancel := context.WithTimeout(ctx, api.SandboxJobCacheOperationSec*time.Second)
		entry := agentstore.SandboxJobCacheProgress{Result: api.SandboxJobCacheResult{Path: c.Paths[index], Status: api.SandboxJobCacheUnavailable}}
		h.restoreJobCachePath(narrow, job, token, c, &entry)
		cancel()
		entry.Result.RestoreMS = max(int64(0), h.now().Sub(start).Milliseconds())
		job.Progress.Cache = append(job.Progress.Cache, entry)
		return true
	}
	return false
}

func (h *Handler) restoreJobCachePath(ctx context.Context, job *agentstore.SandboxJob, token string, c api.SandboxJobCache, entry *agentstore.SandboxJobCacheProgress) {
	store, ok := h.Jobs.(sandboxJobCacheStore)
	if !ok || h.Files == nil || token == "" || len(job.Request.Secrets) > 0 {
		return
	}
	var fileHash string
	if lock := c.LockFile(); lock != "" {
		contents, truncated, err := h.JobClient.ReadSandboxFile(ctx, job.SandboxID, token, path.Join(sandboxJobWorkdir(job), lock), api.SandboxJobCacheFileMaxBytes)
		if err != nil || truncated {
			return
		}
		digest := sha256.Sum256(contents)
		fileHash = hex.EncodeToString(digest[:])
	}
	// The job saves only under its own digest.
	entry.Digest = jobCacheDigest(job, c.Key, entry.Result.Path, fileHash)
	id, err := store.LookupSandboxJobCache(ctx, job.AccountID, entry.Digest)
	if base := baseBranchCacheDigest(job, c.Key, entry.Result.Path, fileHash); base != "" && errors.Is(err, agentstore.ErrNotFound) {
		id, err = store.LookupSandboxJobCache(ctx, job.AccountID, base)
	}
	if errors.Is(err, agentstore.ErrNotFound) {
		entry.Result.Status = api.SandboxJobCacheMiss
		return
	}
	if err != nil {
		return
	}
	snap, err := h.readySnapshot(ctx, job.AccountID, id)
	if err != nil || snap.RequiresAppRead || snap.Bytes > api.SandboxJobCacheArchiveMaxBytes {
		return
	}
	if err = h.importJobCache(ctx, job, token, entry.Result.Path, snap); err != nil {
		return
	}
	entry.Result.Status = api.SandboxJobCacheHit
	entry.Result.Bytes = snap.Bytes
}

// Include the requested ref so a PR cannot populate the default branch's
// cache. A pull request run names its commit, so its number replaces the ref:
// pushes share a cache that no branch or other pull request can read. A pushed
// branch's run uses the branch's name, as a run started with that ref does. Snapshot jobs are isolated by source, even within the same account.
func jobCacheDigest(job *agentstore.SandboxJob, key, dir, fileHash string) string {
	ref := any(job.Request.Ref)
	if pr := job.Request.PullRequest; pr != nil && pr.Branch != "" {
		ref = pr.Branch
	} else if pr != nil {
		ref = map[string]int64{"pull": pr.Number} // Never equal to a ref.
	}
	return jobCacheRefDigest(job, ref, key, dir, fileHash)
}

// baseBranchCacheDigest names the cache that a run of the pull request's base
// branch saved for the same files, or is empty.
func baseBranchCacheDigest(job *agentstore.SandboxJob, key, dir, fileHash string) string {
	pr := job.Request.PullRequest
	if pr == nil || pr.BaseBranch == "" {
		return ""
	}
	return jobCacheRefDigest(job, pr.BaseBranch, key, dir, fileHash)
}

func jobCacheRefDigest(job *agentstore.SandboxJob, ref any, key, dir, fileHash string) string {
	req := job.Request
	build := ""
	if req.TemplateBuild != nil {
		build = req.TemplateBuild.BuildID
	}
	parts := []any{"sandbox-job-v1", job.AccountID, strings.ToLower(req.Repository), req.InstallationID, ref, req.SnapshotID, build, req.Docker, key, dir, fileHash}
	if req.Matrix != "" {
		// Another runtime version can install other files for one lock file.
		parts = append(parts, req.Matrix)
	}
	fields, _ := json.Marshal(parts)
	digest := sha256.Sum256(fields)
	return hex.EncodeToString(digest[:])
}

// Check the bounded compressed archive before sending any bytes to the guest.
// Workspace import applies its own unpacked size and entry limits.
func (h *Handler) importJobCache(ctx context.Context, job *agentstore.SandboxJob, token, dir string, snap agentstore.SandboxSnapshot) error {
	body, err := h.Files.Get(ctx, snap.StorageKey)
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	tmp, err := os.CreateTemp("", "sandbox-job-cache-*.gz")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	defer func() { _ = tmp.Close() }()
	digest := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, digest), io.LimitReader(body, snap.Bytes+1))
	if err != nil {
		return err
	}
	if n != snap.Bytes || hex.EncodeToString(digest.Sum(nil)) != snap.SHA256 {
		return errors.New("cache archive checksum mismatch")
	}
	dest := path.Join(sandboxJobWorkdir(job), dir)
	// The guest publishes the final directory atomically inside its parent.
	if path.Dir(dir) != "." {
		_, err = h.JobClient.SandboxData(ctx, job.SandboxID, token, http.MethodPost, "/files:mkdir", nil, map[string]any{"path": path.Dir(dest), "parents": true})
		if err != nil {
			return err
		}
	}
	_, err = h.JobClient.ImportSandboxWorkspace(ctx, job.SandboxID, token, dest, io.NewSectionReader(tmp, 0, n))
	return err
}

func savingOnlyCache(job *agentstore.SandboxJob) bool {
	return job.State == api.SandboxJobArchiving && nextCacheSave(job) >= 0 &&
		(job.Progress.Archive != nil || len(job.Progress.Artifacts) >= len(jobArchivePaths(job)))
}

func nextCacheSave(job *agentstore.SandboxJob) int {
	if jobCommandOutcome(job) == api.SandboxJobSucceeded {
		for i, entry := range job.Progress.Cache {
			if entry.Result.Status == api.SandboxJobCacheMiss && !entry.Attempted {
				return i
			}
		}
	}
	return -1
}

// Cache writes run after requested artifacts. Checkpoint the attempt before
// the call so the normal cancellation fence also applies to cache snapshots.
func (h *Handler) saveJobCache(ctx context.Context, job *agentstore.SandboxJob, token string, index int) error {
	p := &job.Progress
	attempt := uuid.NewString()
	job.State = api.SandboxJobSavingArchive
	p.CacheAttempt = index + 1
	p.ArchiveAttemptSnapshotID = sandboxproto.JobArchiveSnapshotID(job.SandboxID, attempt)
	p.ArchiveAttemptDeadline = nil
	p.Cache[index].Attempted = true
	if err := h.Jobs.SaveSandboxJob(ctx, *job, 0, false); err != nil {
		return err
	}
	start := h.now()
	narrow, cancel := context.WithTimeout(ctx, api.SandboxJobCacheOperationSec*time.Second)
	archive, err := h.persistJobWorkspace(narrow, job.SandboxID, token, path.Join(sandboxJobWorkdir(job), p.Cache[index].Result.Path), attempt)
	cancel()
	p.Cache[index].Result.SaveMS = max(int64(0), h.now().Sub(start).Milliseconds())
	if err == nil && archive.SnapshotID == p.ArchiveAttemptSnapshotID {
		h.recordJobCache(ctx, job, archive.SnapshotID, archive.Bytes)
	}
	h.finishJobCache(job)
	return nil
}

func (h *Handler) recoverJobCache(ctx context.Context, job *agentstore.SandboxJob) {
	// Missing or ambiguous writes are best effort. Never resend an archive.
	snap, err := h.readySnapshot(ctx, job.AccountID, job.Progress.ArchiveAttemptSnapshotID)
	if err == nil && snap.SandboxID == job.SandboxID && !snap.RequiresAppRead {
		h.recordJobCache(ctx, job, snap.ID, snap.Bytes)
	}
	h.finishJobCache(job)
}

func (h *Handler) recordJobCache(ctx context.Context, job *agentstore.SandboxJob, id string, size int64) {
	if size <= 0 || size > api.SandboxJobCacheArchiveMaxBytes {
		_ = h.Store.RequestSandboxSnapshotDelete(ctx, job.AccountID, id)
		return
	}
	entry := &job.Progress.Cache[job.Progress.CacheAttempt-1]
	entry.SnapshotID = id
	entry.Result.Bytes = size
}

func (h *Handler) finishJobCache(job *agentstore.SandboxJob) {
	job.Progress.CacheAttempt = 0
	if nextCacheSave(job) >= 0 {
		job.State = api.SandboxJobArchiving
		return
	}
	h.finishJob(job, api.SandboxJobSucceeded, nil)
}
