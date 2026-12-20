package builderd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/agentcontextimage"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/rootfs"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
	"github.com/onebox-faas/faas/pkg/storage"
)

// Agent context images (ADR-20261027090019 §2, rollout step 3). When the
// app and environment queues are empty, a builder slot claims a building
// context version and makes its two images:
//
//   - the source image, from the archives agentd stored for its pinned
//     commits, staged and assembled on the host with no VM;
//   - the dependency image: each deps command runs in a builder microVM on
//     the version's agent base image (agentcontextimage.Dockerfile), and the
//     host keeps only the paths the command created.
//
// Both pass the ADR-101 secret scan, are assembled with mkfs.ext4 -d (never
// mounted), published under content keys and remembered per account, so a
// later version with the same archives or lockfiles reuses them.

// ContextImageStore is what the builder needs; *agentcontexts.Store
// implements it.
type ContextImageStore interface {
	ClaimImageBuild(ctx context.Context, owner string) (agentcontexts.ImageClaim, bool, error)
	ExtendImageBuild(ctx context.Context, claim agentcontexts.ImageClaim, owner string) error
	FinishImageBuild(ctx context.Context, claim agentcontexts.ImageClaim, owner string, src, deps agentcontexts.Image) error
	FailImageBuild(ctx context.Context, claim agentcontexts.ImageClaim, owner, code string) error
	ContextImage(ctx context.Context, accountID, kind, key string) (agentcontexts.Image, bool, error)
	RecordContextImage(ctx context.Context, accountID, kind, key string, img agentcontexts.Image) error
}

type contextImageDeps struct {
	store   ContextImageStore
	storage storage.StorageBackend
	mkfs    rootfs.Runner
	owner   string
}

// WithAgentContextImages turns on context image builds. owner names this
// builder in build leases.
func (b *Builderd) WithAgentContextImages(store ContextImageStore, backend storage.StorageBackend, mkfs rootfs.Runner, owner string) *Builderd {
	if store == nil || backend == nil || mkfs == nil {
		b.contextImages = nil
		return b
	}
	b.contextImages = &contextImageDeps{store: store, storage: backend, mkfs: mkfs, owner: owner}
	return b
}

// Version error codes of a failed image build.
const (
	codeContextArchiveMissing = "agent_context_archive_missing"
	codeContextPathMissing    = "agent_context_path_missing"
	codeContextLockfile       = "agent_context_lockfile_missing"
	codeContextSecret         = "agent_context_secret_found"
	codeContextTooLarge       = "agent_context_image_too_large"
	codeContextDepsFailed     = "agent_context_deps_failed"
	codeContextUnavailable    = "agent_context_unavailable"
)

// contextFailure is a build that can never succeed as declared.
type contextFailure struct {
	code string
	err  error
}

func (e *contextFailure) Error() string { return e.code + ": " + e.err.Error() }

func failContext(code string, err error) error { return &contextFailure{code: code, err: err} }

func (b *Builderd) processNextContextImage(ctx context.Context) (BuildResult, error) {
	d := b.contextImages
	if d == nil {
		return BuildResult{}, state.ErrNotFound
	}
	_, release, acquired := b.acquireSlot()
	if !acquired {
		return BuildResult{}, ErrNoSlot
	}
	defer release()
	claim, ok, err := d.store.ClaimImageBuild(ctx, d.owner)
	if err != nil {
		return BuildResult{}, err
	}
	if !ok {
		return BuildResult{}, state.ErrNotFound
	}
	buildCtx, cancel := context.WithTimeout(ctx, 2*time.Duration(api.AgentContextBuildTimeoutSec)*time.Second)
	defer cancel()
	stopLease := d.keepLease(buildCtx, cancel, claim)
	src, deps, err := b.buildContextImages(buildCtx, claim)
	stopLease()
	finish, done := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer done()
	var failure *contextFailure
	switch {
	case errors.As(err, &failure):
		b.log.Info("builderd: agent context image build failed", "version", claim.VersionID, "code", failure.code, "err", failure.err)
		if ferr := d.store.FailImageBuild(finish, claim, d.owner, failure.code); ferr != nil {
			return BuildResult{}, fmt.Errorf("builderd: agent context %s: record failure: %w", claim.VersionID, ferr)
		}
		return BuildResult{BuildID: claim.VersionID}, nil
	case err != nil:
		// Transient: the lease lapses and a builder claims it again, at most
		// AgentContextImageBuildAttempts times.
		return BuildResult{}, fmt.Errorf("builderd: agent context %s: %w", claim.VersionID, err)
	}
	if err := d.store.FinishImageBuild(finish, claim, d.owner, src, deps); err != nil {
		return BuildResult{}, fmt.Errorf("builderd: agent context %s: finish: %w", claim.VersionID, err)
	}
	b.log.Info("builderd: agent context images ready", "version", claim.VersionID, "src_bytes", src.Bytes, "deps_bytes", deps.Bytes)
	return BuildResult{BuildID: claim.VersionID}, nil
}

// keepLease renews the build lease until stopped; losing it cancels the build.
func (d *contextImageDeps) keepLease(ctx context.Context, cancel context.CancelFunc, claim agentcontexts.ImageClaim) func() {
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(api.AgentContextImageLeaseSeconds * time.Second / 3)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				if err := d.store.ExtendImageBuild(ctx, claim, d.owner); errors.Is(err, agentcontexts.ErrBuildLost) {
					cancel()
					return
				}
			}
		}
	}()
	return func() { close(stop); <-done }
}

// contextLayout is where each git source lives inside the images: at the
// root when there is one, under its source name when there are several.
func contextLayout(revs []api.AgentContextRevision) map[string]string {
	var gits []string
	for _, r := range revs {
		if r.Kind == api.AgentContextSourceGit {
			gits = append(gits, r.Source)
		}
	}
	out := map[string]string{}
	for _, g := range gits {
		if len(gits) == 1 {
			out[g] = ""
		} else {
			out[g] = g
		}
	}
	return out
}

func (b *Builderd) buildContextImages(ctx context.Context, claim agentcontexts.ImageClaim) (agentcontexts.Image, agentcontexts.Image, error) {
	d := b.contextImages
	limits, ok := api.LimitsFor(claim.Plan)
	maxBytes := int64(limits.AgentContextImageMaxMB) << 20
	if !ok || maxBytes <= 0 || !claim.Plan.Valid() {
		return agentcontexts.Image{}, agentcontexts.Image{}, failContext(codeContextUnavailable, fmt.Errorf("plan %q has no agent contexts", claim.Plan))
	}
	work, err := os.MkdirTemp(b.cfg.SourceSpoolDir, "agent-context-*")
	if err != nil {
		return agentcontexts.Image{}, agentcontexts.Image{}, err
	}
	defer func() { _ = os.RemoveAll(work) }()
	layout := contextLayout(claim.Revisions)
	srcDir := filepath.Join(work, "src")
	trees, srcKey, err := b.stageContextSources(ctx, claim, layout, srcDir, maxBytes)
	if err != nil {
		return agentcontexts.Image{}, agentcontexts.Image{}, err
	}
	src, err := b.publishContextImage(ctx, claim, agentcontexts.ImageSource, srcKey, srcDir, filepath.Join(work, "src.ext4"), "ctxsrc")
	if err != nil {
		return agentcontexts.Image{}, agentcontexts.Image{}, err
	}
	depsKey, err := contextDepsKey(claim, layout, srcDir)
	if err != nil || depsKey == "" {
		return src, agentcontexts.Image{}, err
	}
	var deps agentcontexts.Image
	if img, found, err := d.store.ContextImage(ctx, claim.AccountID, agentcontexts.ImageDeps, depsKey); err != nil {
		return src, deps, err
	} else if found {
		deps = img
	} else {
		depsDir := filepath.Join(work, "deps")
		if err := b.runContextDeps(ctx, claim, layout, trees, srcDir, depsDir, filepath.Join(work, "deps-src"), maxBytes-src.Bytes); err != nil {
			return src, deps, err
		}
		if deps, err = b.publishContextImage(ctx, claim, agentcontexts.ImageDeps, depsKey, depsDir, filepath.Join(work, "deps.ext4"), "ctxdeps"); err != nil {
			return src, deps, err
		}
	}
	if src.Bytes+deps.Bytes > maxBytes {
		return src, deps, failContext(codeContextTooLarge, fmt.Errorf("source and dependency images take %d bytes; the plan allows %d MB", src.Bytes+deps.Bytes, limits.AgentContextImageMaxMB))
	}
	return src, deps, nil
}

// stageContextSources stages every git source's archive into srcDir and
// returns each source's tree and the source image's key.
func (b *Builderd) stageContextSources(ctx context.Context, claim agentcontexts.ImageClaim, layout map[string]string, srcDir string, maxBytes int64) (map[string]agentcontextimage.Tree, string, error) {
	trees := map[string]agentcontextimage.Tree{}
	var keys []string
	left := maxBytes
	for _, r := range claim.Revisions {
		if r.Kind != api.AgentContextSourceGit {
			continue
		}
		archiveSHA, tree, err := b.stageContextArchive(ctx, claim, r, filepath.Join(srcDir, layout[r.Source]), left)
		if err != nil {
			return nil, "", err
		}
		trees[r.Source] = tree
		keys = append(keys, layout[r.Source]+"="+agentcontextimage.SourceKey(archiveSHA, r.Path))
		if left, err = remaining(srcDir, maxBytes); err != nil {
			return nil, "", err
		}
	}
	if len(keys) == 0 {
		if err := os.MkdirAll(srcDir, 0o755); err != nil {
			return nil, "", err
		}
	}
	sort.Strings(keys)
	return trees, agentcontextimage.SourceKey(strings.Join(keys, "\n"), "layout/v1"), nil
}

func remaining(dir string, maxBytes int64) (int64, error) {
	n, err := rootfs.DirSize(dir)
	if err != nil {
		return 0, err
	}
	return maxBytes - n, nil
}

func (b *Builderd) stageContextArchive(ctx context.Context, claim agentcontexts.ImageClaim, r api.AgentContextRevision, dst string, maxBytes int64) (string, agentcontextimage.Tree, error) {
	d := b.contextImages
	key := agentcontext.ArchiveKey(claim.AccountID, r.Repository, r.Commit)
	body, err := d.storage.Get(ctx, key)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, storage.ErrNotFound) {
		return "", nil, failContext(codeContextArchiveMissing, fmt.Errorf("source %s: no archive of %s@%s", r.Source, r.Repository, r.Commit))
	}
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = body.Close() }()
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return "", nil, err
	}
	archiveMax := api.AgentCheckoutArchiveMaxBytes[claim.Plan.PlanIndex()]
	h := sha256.New()
	tree, err := agentcontextimage.StageArchive(io.TeeReader(io.LimitReader(body, archiveMax+1), h), r.Path, dst, maxBytes)
	switch {
	case errors.Is(err, agentcontextimage.ErrTooLarge):
		return "", nil, failContext(codeContextTooLarge, fmt.Errorf("source %s exceeds the plan's image size", r.Source))
	case errors.Is(err, agentcontextimage.ErrPathMissing):
		return "", nil, failContext(codeContextPathMissing, fmt.Errorf("source %s: %s holds no %s", r.Source, r.Repository, r.Path))
	case err != nil:
		return "", nil, fmt.Errorf("source %s: stage archive: %w", r.Source, err)
	}
	// Hash what StageArchive did not read (the gzip trailer and padding).
	if _, err := io.Copy(h, io.LimitReader(body, archiveMax+1)); err != nil {
		return "", nil, err
	}
	return hex.EncodeToString(h.Sum(nil)), tree, nil
}

// contextDepsKey keys the dependency image over every deps source, or ""
// when the context has none.
func contextDepsKey(claim agentcontexts.ImageClaim, layout map[string]string, srcDir string) (string, error) {
	var keys []string
	for _, r := range claim.Revisions {
		if r.Kind != api.AgentContextSourceDeps {
			continue
		}
		prefix, ok := layout[r.In]
		if !ok {
			return "", failContext(codeContextDepsFailed, fmt.Errorf("deps source %s runs over unknown source %s", r.Source, r.In))
		}
		lock, err := agentcontextimage.LockfileDigest(filepath.Join(srcDir, prefix), r.Lockfiles)
		if errors.Is(err, agentcontextimage.ErrLockfileMissing) {
			return "", failContext(codeContextLockfile, fmt.Errorf("deps source %s: %w", r.Source, err))
		}
		if err != nil {
			return "", err
		}
		keys = append(keys, prefix+"="+agentcontextimage.DepsKey(claim.BaseImage, r.Command, lock))
	}
	if len(keys) == 0 {
		return "", nil
	}
	return agentcontextimage.DepsKey("layout/v1", strings.Join(keys, "\n"), ""), nil
}

// runContextDeps runs each deps command in a builder VM and stages what it
// created under the deps tree.
func (b *Builderd) runContextDeps(ctx context.Context, claim agentcontexts.ImageClaim, layout map[string]string, trees map[string]agentcontextimage.Tree, srcDir, depsDir, spool string, maxBytes int64) error {
	if err := os.MkdirAll(spool, 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(depsDir, 0o755); err != nil {
		return err
	}
	for _, r := range claim.Revisions {
		if r.Kind != api.AgentContextSourceDeps {
			continue
		}
		left, err := remaining(depsDir, maxBytes)
		if err != nil {
			return err
		}
		if left <= 0 {
			return failContext(codeContextTooLarge, fmt.Errorf("dependencies exceed the plan's image size"))
		}
		prefix := layout[r.In]
		if err := b.runContextDep(ctx, claim, r, filepath.Join(srcDir, prefix), trees[r.In], filepath.Join(depsDir, prefix), spool, left); err != nil {
			return err
		}
	}
	return nil
}

func (b *Builderd) runContextDep(ctx context.Context, claim agentcontexts.ImageClaim, r api.AgentContextRevision, tree string, source agentcontextimage.Tree, dst, spool string, maxBytes int64) error {
	f, err := os.CreateTemp(spool, "deps-*.tar.gz")
	if err != nil {
		return err
	}
	h := sha256.New()
	werr := agentcontextimage.DepsBuildSource(tree, r.Command, claim.BaseImage, io.MultiWriter(f, h))
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return fmt.Errorf("deps source %s: build context: %w", r.Source, werr)
	}
	runID := uuid.NewString()
	handle, err := b.vm.Spawn(ctx, VMRequest{BuildID: runID, TenantID: claim.AccountID, DeploymentID: claim.VersionID,
		SourcePath: f.Name(), SourceSHA256: hex.EncodeToString(h.Sum(nil)), DockerfilePath: agentcontextimage.BuildDir + "/Dockerfile",
		Framework: FrameworkDocker, RAMMB: api.BuildVMRAMMB, TimeoutSec: api.AgentContextBuildTimeoutSec, Plan: string(claim.Plan)})
	if err != nil {
		return fmt.Errorf("deps source %s: spawn builder: %w", r.Source, err)
	}
	if !b.registerActiveVM(runID, handle) {
		_ = b.vm.Cancel(ctx, runID)
		_, _ = b.vm.WaitForCompletion(ctx, handle)
		return ErrDraining
	}
	defer b.unregisterActiveVM(runID)
	outcome, err := b.vm.WaitForCompletion(ctx, handle)
	defer cleanupEnvironmentExport(outcome, runID)
	if err != nil {
		return fmt.Errorf("deps source %s: builder: %w", r.Source, err)
	}
	if outcome.ExitCode != 0 {
		return failContext(codeContextDepsFailed, fmt.Errorf("deps source %s: %q exited %d: %s", r.Source, r.Command, outcome.ExitCode, tailWholeLines(outcome.LogTail, 2048)))
	}
	if !filepath.IsAbs(outcome.ExportDir) || filepath.Base(outcome.ExportDir) != runID || outcome.OCIImage != filepath.Join(outcome.ExportDir, "build", "out", "image.tar") {
		return failContext(codeContextDepsFailed, fmt.Errorf("deps source %s: unexpected builder export", r.Source))
	}
	convert, err := os.MkdirTemp(spool, "oci-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(convert) }()
	err = agentcontextimage.StageDeps(outcome.OCIImage, convert, source, dst, maxBytes)
	switch {
	case errors.Is(err, agentcontextimage.ErrTooLarge):
		return failContext(codeContextTooLarge, fmt.Errorf("deps source %s: dependencies exceed the plan's image size", r.Source))
	case errors.Is(err, agentcontextimage.ErrBadOutput):
		return failContext(codeContextDepsFailed, fmt.Errorf("deps source %s: %w", r.Source, err))
	}
	return err
}

// publishContextImage reuses the account's image under key, or scans,
// assembles and publishes the staged tree.
func (b *Builderd) publishContextImage(ctx context.Context, claim agentcontexts.ImageClaim, kind, key, dir, out, label string) (agentcontexts.Image, error) {
	d := b.contextImages
	if img, found, err := d.store.ContextImage(ctx, claim.AccountID, kind, key); err != nil || found {
		return img, err
	}
	findings, err := agentcontextimage.Scan(dir)
	if err != nil {
		return agentcontexts.Image{}, fmt.Errorf("scan %s image: %w", kind, err)
	}
	if len(findings) > 0 {
		return agentcontexts.Image{}, failContext(codeContextSecret, fmt.Errorf("%s image: %d secrets, first in %s", kind, len(findings), findings[0].File))
	}
	n, err := agentcontextimage.Assemble(ctx, d.mkfs, dir, out, label)
	if err != nil {
		return agentcontexts.Image{}, err
	}
	f, err := os.Open(out)
	if err != nil {
		return agentcontexts.Image{}, err
	}
	defer func() { _ = f.Close() }()
	img := agentcontexts.Image{StorageKey: agentcontext.ImageStorageKey(claim.AccountID, kind, key), Bytes: n}
	if err := d.storage.Put(ctx, img.StorageKey, f); err != nil {
		return agentcontexts.Image{}, fmt.Errorf("publish %s image: %w", kind, err)
	}
	if err := d.store.RecordContextImage(ctx, claim.AccountID, kind, key, img); err != nil {
		return agentcontexts.Image{}, err
	}
	return img, nil
}
