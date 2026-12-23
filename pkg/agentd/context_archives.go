package agentd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
	"github.com/onebox-faas/faas/pkg/storage"
)

// ContextArchives stores the archive of each commit a context version pins
// (ADR-20261027090019 §2, rollout step 3) at agentcontext.ArchiveKey, so
// builderd builds images without reaching GitHub. agentd already holds the
// githubd connection for resolution; the archive is fetched once per
// account, repository and commit.
type ContextArchives struct {
	Source  SourceFetcher
	Storage storage.StorageBackend
	// TempDir holds archives while they are fetched; empty: the OS default.
	TempDir string
}

func (a *ContextArchives) ensure(ctx context.Context, claim agentcontexts.BuildClaim, inst int64, s api.AgentContextSource, commit string) error {
	key := agentcontext.ArchiveKey(claim.AccountID, s.Repository, commit)
	r, err := a.Storage.Get(ctx, key)
	if err == nil {
		_ = r.Close()
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, storage.ErrNotFound) {
		return fmt.Errorf("context archive %s: %w", key, err)
	}
	if !claim.Plan.Valid() {
		return fmt.Errorf("context archive: account plan %q is unknown", claim.Plan)
	}
	max := api.AgentCheckoutArchiveMaxBytes[claim.Plan.PlanIndex()]
	res, err := a.Source.StreamSourceRef(ctx, claim.AccountID, inst, s.Repository, commit, max)
	if err != nil {
		var cerr *CheckoutError
		if errors.As(classifyFetch(err), &cerr) {
			return &resolveError{codeRefNotFound, fmt.Sprintf("source %s: %s@%s cannot be fetched: %v", s.Name, s.Repository, commit, err)}
		}
		return err
	}
	tmp, err := os.CreateTemp(a.TempDir, "agent-context-*.tar.gz")
	if err != nil {
		_ = res.Body.Close()
		return fmt.Errorf("context archive: temp file: %w", err)
	}
	defer func() { _ = tmp.Close(); _ = os.Remove(tmp.Name()) }()
	n, copyErr := io.Copy(tmp, io.LimitReader(res.Body, max+1))
	if err := errors.Join(copyErr, res.Body.Close()); err != nil {
		return fmt.Errorf("context archive: fetch: %w", err)
	}
	switch {
	case res.Stats.Truncated || n > max:
		return &resolveError{codeArchiveTooLarge, fmt.Sprintf("source %s: the archive of %s@%s exceeds %d bytes", s.Name, s.Repository, commit, max)}
	case n == 0:
		return &resolveError{codeRefNotFound, fmt.Sprintf("source %s: the archive of %s@%s is empty", s.Name, s.Repository, commit)}
	case res.Stats.ResolvedCommitSHA != "" && res.Stats.ResolvedCommitSHA != commit:
		return &resolveError{codeRefNotFound, fmt.Sprintf("source %s: githubd resolved %s, not %s", s.Name, res.Stats.ResolvedCommitSHA, commit)}
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("context archive: rewind: %w", err)
	}
	if err := a.Storage.Put(ctx, key, io.LimitReader(tmp, n)); err != nil {
		return fmt.Errorf("context archive: store: %w", err)
	}
	return nil
}
