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
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentcontextimage"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/rootfs"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agentsetups"
	"github.com/onebox-faas/faas/pkg/storage"
)

// Agent setups (ADR-20261231150500 §4). Runs wait for a setup, so a builder
// slot takes one before a context image, and after the app and Run
// environment queues. The setup command runs in a builder microVM over the
// commit's files, and the host makes an image of what it created in the
// repository and in the run user's home.

// AgentSetupStore is the part of *agentsetups.Store that builds need.
type AgentSetupStore interface {
	ClaimBuild(ctx context.Context, owner string) (agentsetups.Claim, bool, error)
	ExtendBuild(ctx context.Context, c agentsetups.Claim, owner string) error
	FinishBuild(ctx context.Context, c agentsetups.Claim, owner string, b agentsetups.Built) error
	FailBuild(ctx context.Context, c agentsetups.Claim, owner string, f agentsetups.Failure) error
}

type agentSetupDeps struct {
	store   AgentSetupStore
	storage storage.StorageBackend
	mkfs    rootfs.Runner
	owner   string
}

// WithAgentSetups turns on setup builds. owner names this builder in build
// leases.
func (b *Builderd) WithAgentSetups(store AgentSetupStore, backend storage.StorageBackend, mkfs rootfs.Runner, owner string) *Builderd {
	b.agentSetups = &agentSetupDeps{store: store, storage: backend, mkfs: mkfs, owner: owner}
	return b
}

// setupFailure ends a setup. Any other error leaves it to the next claim.
type setupFailure struct {
	agentsetups.Failure
	err error
}

func (e *setupFailure) Error() string { return e.Code + ": " + e.err.Error() }

func failSetup(code, log string, err error) error {
	return &setupFailure{Failure: agentsetups.Failure{Code: code, LogTail: log}, err: err}
}

func (b *Builderd) processNextAgentSetup(ctx context.Context) (BuildResult, error) {
	d := b.agentSetups
	if d == nil {
		return BuildResult{}, state.ErrNotFound
	}
	_, release, acquired := b.acquireSlot()
	if !acquired {
		return BuildResult{}, ErrNoSlot
	}
	defer release()
	claim, ok, err := d.store.ClaimBuild(ctx, d.owner)
	if err != nil {
		return BuildResult{}, fmt.Errorf("builderd: %w", err)
	}
	if !ok {
		return BuildResult{}, state.ErrNotFound
	}
	buildCtx, cancel := context.WithTimeout(ctx, 2*api.AgentContextBuildTimeoutSec*time.Second)
	defer cancel()
	stopLease := d.keepLease(buildCtx, cancel, claim)
	built, err := b.buildAgentSetup(buildCtx, claim)
	stopLease()
	finish, done := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer done()
	var failure *setupFailure
	switch {
	case errors.As(err, &failure):
		b.log.Info("builderd: agent setup failed", "setup", claim.ID, "code", failure.Code, "err", failure.err)
		err = d.store.FailBuild(finish, claim, d.owner, failure.Failure)
	case err == nil:
		b.log.Info("builderd: agent setup ready", "setup", claim.ID, "bytes", built.Bytes)
		err = d.store.FinishBuild(finish, claim, d.owner, built)
	}
	if err != nil {
		return BuildResult{}, fmt.Errorf("builderd: agent setup %s: %w", claim.ID, err)
	}
	return BuildResult{BuildID: claim.ID}, nil
}

// keepLease renews the build lease until stopped. Losing it cancels the build.
func (d *agentSetupDeps) keepLease(ctx context.Context, cancel context.CancelFunc, claim agentsetups.Claim) func() {
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(api.AgentSetupLeaseSec * time.Second / 3)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				if err := d.store.ExtendBuild(ctx, claim, d.owner); errors.Is(err, agentsetups.ErrLeaseLost) {
					cancel()
					return
				}
			}
		}
	}()
	return func() { close(stop); <-done }
}

func (b *Builderd) buildAgentSetup(ctx context.Context, claim agentsetups.Claim) (agentsetups.Built, error) {
	limits, ok := api.LimitsFor(claim.Plan)
	maxBytes := int64(limits.AgentContextImageMaxMB) << 20
	if !ok || !claim.Plan.Valid() || maxBytes <= 0 {
		return agentsetups.Built{}, failSetup(agentsetups.CodeInterrupted, "", fmt.Errorf("plan %q has no agent setups", claim.Plan))
	}
	work, err := os.MkdirTemp(b.cfg.SourceSpoolDir, "agent-setup-*")
	if err != nil {
		return agentsetups.Built{}, err
	}
	defer func() { _ = os.RemoveAll(work) }()
	repo, out := filepath.Join(work, "repo"), filepath.Join(work, "out")
	tree, err := b.stageSetupRepo(ctx, claim, work, repo)
	if err != nil {
		return agentsetups.Built{}, err
	}
	changed, err := b.runAgentSetup(ctx, claim, work, repo, tree, out, maxBytes)
	if err != nil {
		return agentsetups.Built{}, err
	}
	built, err := b.publishAgentSetup(ctx, claim, out, filepath.Join(work, "setup.ext4"), maxBytes)
	built.ChangedFiles = changed
	return built, err
}

// stageSetupRepo unpacks the run's input image, the commit's archive, into dir.
func (b *Builderd) stageSetupRepo(ctx context.Context, claim agentsetups.Claim, work, dir string) (agentcontextimage.Tree, error) {
	if !agentrunproto.ValidInputKey(claim.Spec.InputKey, claim.AccountID) {
		return nil, failSetup(agentsetups.CodeInterrupted, "", fmt.Errorf("input %q is not the account's", claim.Spec.InputKey))
	}
	body, err := b.agentSetups.storage.Get(ctx, claim.Spec.InputKey)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, storage.ErrNotFound) {
		return nil, failSetup(agentsetups.CodeInterrupted, "", errors.New("the commit's files are not stored any more"))
	}
	if err != nil {
		return nil, fmt.Errorf("read the commit's files: %w", err)
	}
	defer func() { _ = body.Close() }()
	drive, err := os.Create(filepath.Join(work, "input.img"))
	if err != nil {
		return nil, err
	}
	defer func() { _ = drive.Close(); _ = os.Remove(drive.Name()) }()
	if _, err := io.Copy(drive, io.LimitReader(body, agentrunproto.InputDriveBytes)); err != nil {
		return nil, fmt.Errorf("read the commit's files: %w", err)
	}
	archive, err := agentrunproto.OpenInputArchive(drive, agentrunproto.Checkout{SHA256: claim.Spec.InputSHA256, Bytes: claim.Spec.InputBytes})
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	tree, err := agentcontextimage.StageArchive(archive, "", dir, api.AgentCheckoutExtractedMaxBytes[claim.Plan.PlanIndex()])
	if errors.Is(err, agentcontextimage.ErrTooLarge) {
		return nil, failSetup(agentsetups.CodeTooLarge, "The repository is larger than a run takes.\n", err)
	}
	return tree, err
}

// runAgentSetup runs the command in a builder VM and stages what it created
// into out. It returns the repository's files that the command changed.
func (b *Builderd) runAgentSetup(ctx context.Context, claim agentsetups.Claim, work, repo string, tree agentcontextimage.Tree, out string, maxBytes int64) ([]string, error) {
	f, err := os.Create(filepath.Join(work, "source.tar.gz"))
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	err = agentcontextimage.SetupBuildSource(repo, claim.Spec.Command, claim.Spec.BaseImage, io.MultiWriter(f, h))
	if err := errors.Join(err, f.Close()); err != nil {
		return nil, fmt.Errorf("build context: %w", err)
	}
	runID := uuid.NewString()
	outcome, err := b.runContextVM(ctx, VMRequest{BuildID: runID, TenantID: claim.AccountID, DeploymentID: claim.ID,
		SourcePath: f.Name(), SourceSHA256: hex.EncodeToString(h.Sum(nil)), DockerfilePath: agentcontextimage.BuildDir + "/Dockerfile",
		Framework: FrameworkDocker, RAMMB: api.BuildVMRAMMB, TimeoutSec: api.AgentContextBuildTimeoutSec, Plan: string(claim.Plan)})
	defer cleanupEnvironmentExport(outcome, runID)
	if err != nil {
		return nil, err
	}
	if outcome.ExitCode != 0 {
		return nil, setupOutcome(outcome)
	}
	if !contextExport(outcome, runID) {
		return nil, errors.New("unexpected builder export")
	}
	convert := filepath.Join(work, "oci")
	if err := os.Mkdir(convert, 0o700); err != nil {
		return nil, err
	}
	changed, err := agentcontextimage.StageSetup(outcome.OCIImage, convert, repo, tree, out, maxBytes)
	if errors.Is(err, agentcontextimage.ErrTooLarge) {
		return nil, setupTooLarge(maxBytes, err)
	}
	return changed, err
}

// setupOutcome says whose fault a failed build was: the command's when it
// ended with an error, took too long or used up the builder's memory.
func setupOutcome(o BuildOutcome) error {
	log := tailWholeLines(agentcontextimage.SetupLog(o.LogTail), api.AgentSetupLogTailMaxBytes-256)
	if code, ended := agentcontextimage.SetupExit(o.LogTail); ended && code != 0 {
		return &setupFailure{Failure: agentsetups.Failure{Code: agentsetups.CodeCommand, ExitCode: &code, LogTail: log},
			err: fmt.Errorf("the command exited %d", code)}
	}
	err := fmt.Errorf("the builder exited %d: %s", o.ExitCode, tailWholeLines(o.LogTail, 2048))
	switch {
	case o.PreemptedForTenants:
		return err
	case o.FailureClass == "FailureTimeout":
		return failSetup(agentsetups.CodeCommand, log+fmt.Sprintf("The command took longer than %d minutes.\n", api.AgentContextBuildTimeoutSec/60), err)
	case o.FailureClass == "FailureOOM":
		return failSetup(agentsetups.CodeCommand, log+fmt.Sprintf("The command used more than the build's %d MB of memory.\n", api.BuildVMRAMMB), err)
	}
	return err
}

func setupTooLarge(maxBytes int64, err error) error {
	return failSetup(agentsetups.CodeTooLarge, fmt.Sprintf("The setup is larger than the plan's %d MB.\n", maxBytes>>20), err)
}

func (b *Builderd) publishAgentSetup(ctx context.Context, claim agentsetups.Claim, dir, out string, maxBytes int64) (agentsetups.Built, error) {
	findings, err := agentcontextimage.Scan(dir)
	if err != nil {
		return agentsetups.Built{}, fmt.Errorf("scan for secrets: %w", err)
	}
	if len(findings) > 0 {
		return agentsetups.Built{}, failSetup(agentsetups.CodeSecret, fmt.Sprintf("%s, which the command created, holds a secret.\n", findings[0].File),
			fmt.Errorf("%d secrets", len(findings)))
	}
	n, err := agentcontextimage.AssembleSetup(ctx, b.agentSetups.mkfs, dir, out, maxBytes)
	if errors.Is(err, agentcontextimage.ErrTooLarge) {
		return agentsetups.Built{}, setupTooLarge(maxBytes, err)
	}
	if err != nil {
		return agentsetups.Built{}, err
	}
	f, err := os.Open(out) //nolint:forbidigo // out is the image AssembleSetup just wrote in the build's own work directory
	if err != nil {
		return agentsetups.Built{}, err
	}
	defer func() { _ = f.Close() }()
	key := agentrunproto.SetupImageKey(claim.AccountID, claim.Key)
	if err := b.agentSetups.storage.Put(ctx, key, f); err != nil {
		return agentsetups.Built{}, fmt.Errorf("store the setup: %w", err)
	}
	return agentsetups.Built{StorageKey: key, Bytes: n}, nil
}
