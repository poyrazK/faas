package agentd

// A session's git source (ADR-20261129120000 §2). agentd fetches the commit
// archive through githubd, which holds the installation tokens, rewrites it
// without GitHub's top-level directory and keeps it in the artifact store
// under the account's workspaces, where vmmd unpacks it into /workspace as
// it does a persisted workspace. A later session of the same commit reuses
// it; the sweep deletes archives no session used for
// SandboxSourceRetentionDays. No credential and no git history reach the VM.

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// SandboxSourceStore is the state sources need; *agentstore.Store
// implements it.
type SandboxSourceStore interface {
	UseSandboxSource(ctx context.Context, accountID string, installationID int64, repository, commit string) (agentstore.StoredSandboxSource, bool, error)
	RecordSandboxSource(ctx context.Context, accountID string, installationID int64, repository, commit string, src agentstore.StoredSandboxSource) error
	RecordSandboxSourceCommit(ctx context.Context, id, token, commit string) error
	StaleSandboxSources(ctx context.Context, cutoff time.Time, limit int) ([]agentstore.StoredSandboxSource, error)
	DeleteSandboxSource(ctx context.Context, id string, cutoff time.Time) (bool, error)
}

// SandboxSources prepares sessions' git sources.
type SandboxSources struct {
	Source  SourceFetcher
	Storage storage.StorageBackend
	Store   SandboxSourceStore
	// TempDir holds archives while they are rewritten; empty: the OS
	// default.
	TempDir string
}

// Outcome codes of a session whose source cannot be fetched.
const (
	sandboxOutcomeSource         = "source_failed"
	sandboxOutcomeSourceTooLarge = "source_too_large"
)

// sandboxSourceSweepBatch bounds the archives one sweep deletes.
const sandboxSourceSweepBatch = 100

// Prepare returns the workspace archive key of the claim's source, fetching
// it unless a kept archive of the commit exists, and records the commit on
// the session. A *CheckoutError can never succeed for this session.
func (c *SandboxSources) Prepare(ctx context.Context, claim agentstore.SandboxClaim) (string, error) {
	src := claim.Source
	plan := api.Plan(claim.Plan)
	if src == nil || !plan.Valid() {
		return "", errors.New("agentd: source: the session names none")
	}
	if isFullCommit(src.Ref) {
		key, ok, err := c.kept(ctx, claim, src.Ref)
		if err != nil || ok {
			return key, err
		}
	}
	idx := plan.PlanIndex()
	res, err := c.Source.StreamSourceRef(ctx, claim.AccountID, src.InstallationID, src.Repository, src.Ref, api.AgentCheckoutArchiveMaxBytes[idx])
	if err != nil {
		return "", classifyFetch(err)
	}
	tmp, err := os.CreateTemp(c.TempDir, "sandbox-source-*.tar.gz")
	if err != nil {
		_ = res.Body.Close()
		return "", fmt.Errorf("agentd: source: temp file: %w", err)
	}
	defer func() { _ = tmp.Close(); _ = os.Remove(tmp.Name()) }()
	limits := sourceLimits{archive: api.AgentCheckoutArchiveMaxBytes[idx], extracted: api.AgentCheckoutExtractedMaxBytes[idx],
		entries: api.AgentCheckoutEntriesMax}
	n, rewriteErr := rewriteSourceArchive(tmp, res.Body, limits)
	closeErr := res.Body.Close()
	commit := strings.ToLower(res.Stats.ResolvedCommitSHA)
	switch {
	case res.Stats.Truncated || errors.Is(rewriteErr, errSourceTooLarge):
		return "", &CheckoutError{Code: sandboxOutcomeSourceTooLarge, Err: fmt.Errorf("the repository exceeds the plan's checkout limits: %w", rewriteErr)}
	case errors.Is(rewriteErr, errSourceArchive):
		return "", &CheckoutError{Code: sandboxOutcomeSource, Err: rewriteErr}
	case rewriteErr != nil || closeErr != nil:
		return "", classifyFetch(errors.Join(rewriteErr, closeErr))
	case !isFullCommit(commit):
		return "", fmt.Errorf("agentd: source: githubd resolved no commit for %q", src.Ref)
	case isFullCommit(src.Ref) && commit != src.Ref:
		return "", &CheckoutError{Code: sandboxOutcomeSource, Err: fmt.Errorf("githubd resolved commit %s, not %s", commit, src.Ref)}
	}
	if key, ok, err := c.kept(ctx, claim, commit); err != nil || ok {
		return key, err
	}
	key := sandboxSourceKey(claim.AccountID, src, commit)
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return "", fmt.Errorf("agentd: source: rewind archive: %w", err)
	}
	if err := c.Storage.Put(ctx, key, tmp); err != nil {
		return "", fmt.Errorf("agentd: source: store archive: %w", err)
	}
	if err := c.Store.RecordSandboxSource(ctx, claim.AccountID, src.InstallationID, src.Repository, commit,
		agentstore.StoredSandboxSource{StorageKey: key, Bytes: n}); err != nil {
		return "", err
	}
	return key, c.Store.RecordSandboxSourceCommit(ctx, claim.ID, claim.LeaseToken, commit)
}

// kept returns the kept archive of commit, recording the commit on the
// session; ok is false when there is none.
func (c *SandboxSources) kept(ctx context.Context, claim agentstore.SandboxClaim, commit string) (string, bool, error) {
	src := claim.Source
	stored, ok, err := c.Store.UseSandboxSource(ctx, claim.AccountID, src.InstallationID, src.Repository, commit)
	if err != nil || !ok {
		return "", false, err
	}
	return stored.StorageKey, true, c.Store.RecordSandboxSourceCommit(ctx, claim.ID, claim.LeaseToken, commit)
}

// Sweep deletes kept archives no session used for SandboxSourceRetentionDays.
// A row goes first, so no later session finds an archive being deleted.
func (c *SandboxSources) Sweep(ctx context.Context, now time.Time) (int, error) {
	cutoff := now.Add(-time.Duration(api.SandboxSourceRetentionDays) * 24 * time.Hour)
	stale, err := c.Store.StaleSandboxSources(ctx, cutoff, sandboxSourceSweepBatch)
	if err != nil {
		return 0, err
	}
	deleted := 0
	for _, src := range stale {
		gone, err := c.Store.DeleteSandboxSource(ctx, src.ID, cutoff)
		if err != nil {
			return deleted, err
		}
		if !gone {
			continue
		}
		if err := c.Storage.Delete(ctx, src.StorageKey); err != nil && !errors.Is(err, storage.ErrNotFound) && !errors.Is(err, os.ErrNotExist) {
			return deleted, fmt.Errorf("agentd: source: delete archive: %w", err)
		}
		deleted++
	}
	return deleted, nil
}

// sandboxSourceKey is where an account's archive of a commit is kept: under
// its workspaces, the only prefix vmmd unpacks a session's files from.
func sandboxSourceKey(accountID string, src *agentstore.SandboxSource, commit string) string {
	repo := sha256.Sum256([]byte(src.Repository))
	return "agents/workspaces/" + accountID + "/sources/" + strconv.FormatInt(src.InstallationID, 10) + "/" +
		hex.EncodeToString(repo[:]) + "/" + commit + ".tar.gz"
}

func isFullCommit(ref string) bool {
	if len(ref) != 40 {
		return false
	}
	_, err := hex.DecodeString(ref)
	return err == nil && ref == strings.ToLower(ref)
}

var (
	errSourceTooLarge = errors.New("agentd: source: the archive unpacks past the plan's limits")
	errSourceArchive  = errors.New("agentd: source: the archive is not a repository archive")
)

// sourceLimits bound what a source archive may hold.
type sourceLimits struct {
	archive   int64
	extracted int64
	entries   int
}

// rewriteSourceArchive copies GitHub's commit archive to w without its
// top-level directory and its pax global header, keeping regular files,
// directories and symlinks with safe relative names, and returns the bytes
// written. The guest checks every entry again as it unpacks.
func rewriteSourceArchive(w io.Writer, archive io.Reader, limits sourceLimits) (int64, error) {
	zr, err := gzip.NewReader(io.LimitReader(archive, limits.archive+1))
	if err != nil {
		return 0, fmt.Errorf("%w: %w", errSourceArchive, err)
	}
	counted := &countingWriter{w: w}
	zw := gzip.NewWriter(counted)
	tw := tar.NewWriter(zw)
	tr := tar.NewReader(zr)
	var extracted int64
	entries := 0
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, fmt.Errorf("%w: %w", errSourceArchive, err)
		}
		name, ok := strippedSourceName(hdr.Name)
		if hdr.Typeflag == tar.TypeXGlobalHeader || !ok {
			continue
		}
		switch hdr.Typeflag {
		case tar.TypeReg, tar.TypeDir, tar.TypeSymlink:
		default:
			continue
		}
		if entries++; entries > limits.entries {
			return 0, errSourceTooLarge
		}
		if extracted += max(hdr.Size, 0); extracted > limits.extracted {
			return 0, errSourceTooLarge
		}
		out := &tar.Header{Name: name, Typeflag: hdr.Typeflag, Mode: hdr.Mode & 0o777, Size: hdr.Size, ModTime: hdr.ModTime,
			Linkname: hdr.Linkname, Format: tar.FormatPAX}
		if hdr.Typeflag != tar.TypeReg {
			out.Size = 0
		}
		if err := tw.WriteHeader(out); err != nil {
			return 0, err
		}
		if hdr.Typeflag == tar.TypeReg {
			if _, err := io.CopyN(tw, tr, hdr.Size); err != nil {
				return 0, fmt.Errorf("%w: %w", errSourceArchive, err)
			}
		}
	}
	if entries == 0 {
		return 0, fmt.Errorf("%w: it holds no files", errSourceArchive)
	}
	if err := errors.Join(tw.Close(), zw.Close()); err != nil {
		return 0, err
	}
	return counted.n, nil
}

// strippedSourceName drops an archive entry's first path element, GitHub's
// <owner>-<repo>-<sha>/, and refuses absolute or escaping names.
func strippedSourceName(name string) (string, bool) {
	_, rest, found := strings.Cut(strings.TrimPrefix(name, "./"), "/")
	if !found || rest == "" || strings.HasPrefix(rest, "/") {
		return "", false
	}
	clean := path.Clean(rest)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", false
	}
	if strings.HasSuffix(rest, "/") {
		clean += "/"
	}
	return clean, true
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// prepareSource points a new session's start at its git source, fetched
// if need be. It reports false when the claim ended or went back to the
// queue instead. A resume, fork or reattach keeps the files it has.
func (s *Sandboxes) prepareSource(ctx context.Context, claim *agentstore.SandboxClaim) bool {
	if claim.Source == nil || claim.Resuming || claim.Reattach != nil || claim.ForkOf != "" {
		return true
	}
	if s.scfg.Sources == nil {
		s.finish(ctx, *claim, &sessionEnd{agentstore.SandboxFailed, sandboxOutcomeSource, "this control plane cannot fetch git sources"})
		return false
	}
	key, err := s.scfg.Sources.Prepare(ctx, *claim)
	var final *CheckoutError
	switch {
	case errors.As(err, &final):
		s.log.Info("agentd: sandbox source refused", "sandbox_id", claim.ID, "code", final.Code, "err", err)
		s.finish(ctx, *claim, &sessionEnd{agentstore.SandboxFailed, final.Code, "the session's repository could not be fetched: " + sourceRefusal(final)})
		return false
	case err != nil:
		s.requeue(ctx, *claim, err)
		return false
	}
	claim.WorkspaceKey = key
	return true
}

// sourceRefusal says why a source cannot be fetched, without githubd's
// internals.
func sourceRefusal(err *CheckoutError) string {
	if err.Code == sandboxOutcomeSourceTooLarge {
		return "it exceeds the plan's checkout limits"
	}
	var problem *api.Problem
	if errors.As(err, &problem) && problem.Detail != "" {
		return problem.Detail
	}
	return "check the repository, ref and GitHub App installation"
}

// sweepSources deletes git source archives no session used for
// SandboxSourceRetentionDays.
func (s *Sandboxes) sweepSources(ctx context.Context) error {
	if s.scfg.Sources == nil {
		return nil
	}
	n, err := s.scfg.Sources.Sweep(ctx, s.now())
	if n > 0 {
		s.log.Info("agentd: deleted unused sandbox sources", "deleted", n)
	}
	return err
}
