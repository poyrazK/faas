package agentd

// Files a one-call desktop run leaves (ADR-20261215080439 amendment 8). The
// run gets an output folder before its first action. Once the model is done,
// outboundd hands the run back with how it ends: agentd has vmmd store the
// folder's files and ends the run with them, and only then does its desktop
// close. A file that cannot be kept never changes how the run ends.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxextract"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// desktopRunFileStore is the surface agentd keeps runs' files through;
// *agentstore.Store implements it.
type desktopRunFileStore interface {
	EndHeldSandboxDesktopRun(ctx context.Context, runID string, files agentstore.SandboxDesktopRunFiles) (bool, error)
	ExpiredSandboxDesktopRunFiles(ctx context.Context, retention time.Duration, limit int) (map[string][]string, error)
	MarkSandboxDesktopRunFilesDeleted(ctx context.Context, runID string) error
}

// prepareDesktopRunFiles makes the run's output folder before its first
// action. Without it the run goes on: the model may still make the folder.
func (s *Sandboxes) prepareDesktopRunFiles(ctx context.Context, work *desktopRunWork) {
	op := api.SandboxDesktopRunFilesPrepare
	if work.run.FilesMode == api.SandboxDesktopRunFilesDownloads {
		op = api.SandboxDesktopRunFilesPrepareDownloads
	}
	if _, _, err := s.desktopRunFilesAction(ctx, work, op); err != nil {
		s.log.Warn("agentd: make a desktop run's output folder", "run_id", work.run.ID, "err", err)
	}
}

// endDesktopRunWithFiles stores the output folder's files and ends the run.
func (s *Sandboxes) endDesktopRunWithFiles(ctx context.Context, work *desktopRunWork) {
	store, ok := work.store.(desktopRunFileStore)
	if !ok {
		return
	}
	files := s.collectDesktopRunFiles(ctx, work)
	ended, err := store.EndHeldSandboxDesktopRun(ctx, work.run.ID, files)
	if err != nil {
		// The run stays held: the next pump reads the same action's result.
		s.log.Warn("agentd: end a desktop run with its files", "run_id", work.run.ID, "err", err)
		return
	}
	if ended {
		return
	}
	// Cancelled, or ended with its session, while the files were stored: no
	// run lists them.
	for _, f := range files.Kept {
		if err := deleteObject(ctx, s.scfg.Workspaces, f.Key); err != nil {
			s.log.Warn("agentd: delete a file no desktop run lists", "run_id", work.run.ID, "err", err)
		}
	}
}

func (s *Sandboxes) collectDesktopRunFiles(ctx context.Context, work *desktopRunWork) agentstore.SandboxDesktopRunFiles {
	if s.scfg.Workspaces == nil {
		return agentstore.SandboxDesktopRunFiles{Error: "files are not stored on this installation"}
	}
	output, actionID, err := s.desktopRunFilesAction(ctx, work, api.SandboxDesktopRunFilesCollect)
	if err != nil {
		s.log.Warn("agentd: store a desktop run's files", "run_id", work.run.ID, "err", err)
		return agentstore.SandboxDesktopRunFiles{Error: "the desktop's files could not be saved: " + sandboxextract.Cut(err.Error(), 500)}
	}
	var got api.SandboxDesktopRunCollected
	if err := json.Unmarshal(output, &got); err != nil {
		return agentstore.SandboxDesktopRunFiles{Error: "the desktop's files could not be read"}
	}
	claim := work.as.ss.claim
	out := agentstore.SandboxDesktopRunFiles{LeftOut: max(0, got.LeftOut)}
	for _, f := range got.Files {
		if f.N < 1 || f.N > api.SandboxDesktopRunFilesMax || f.Size < 1 || !api.ValidSandboxDesktopRunFileName(f.Name) {
			out.LeftOut++
			continue
		}
		out.Kept = append(out.Kept, agentstore.SandboxDesktopRunFile{Name: f.Name, Size: f.Size, SHA256: f.SHA256,
			Key: storagekey.SandboxRunFile(claim.AccountID, claim.ID, actionID, f.N)})
	}
	return out
}

// desktopRunFilesAction runs one desktop_run_files operation, once per run,
// and answers its output and the action's ID. Unlike the model's own
// actions, its failure is not the run's.
func (s *Sandboxes) desktopRunFilesAction(ctx context.Context, work *desktopRunWork, op string) ([]byte, string, error) {
	claim := work.as.ss.claim
	key := "run:" + work.run.ID + ":files:" + op
	var a agentstore.SandboxAction
	var err error
	for range 5 {
		a, _, err = work.store.CreateSandboxAPIAction(ctx, claim.AccountID, claim.ID, api.SandboxDesktopActionRunFiles,
			agentstore.SandboxActionArgs{Text: op}, key, 1)
		if !errors.Is(err, agentstore.ErrSandboxActionBusy) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if errors.Is(err, agentstore.ErrNotFound) {
		return nil, "", errors.New("the desktop ended first")
	}
	if err != nil {
		return nil, "", fmt.Errorf("record the action: %w", err)
	}
	s.actions.touch(s.now())
	res := s.awaitDesktopRunAction(ctx, work, a.Seq, time.Duration(api.SandboxDesktopRunFilesTimeoutSec)*time.Second+2*sandboxActionSlack)
	if res.ExitCode == nil || *res.ExitCode != 0 {
		return nil, "", errors.New(desktopRunActionError(res))
	}
	return res.Output, a.ID, nil
}

// sweepDesktopRunFiles deletes runs' files SandboxDesktopRunFilesRetentionDays
// after the runs ended. The runs still list them.
func (s *Sandboxes) sweepDesktopRunFiles(ctx context.Context) error {
	store, ok := s.store.(desktopRunFileStore)
	if !ok || s.scfg.Workspaces == nil {
		return nil
	}
	due, err := store.ExpiredSandboxDesktopRunFiles(ctx, time.Duration(api.SandboxDesktopRunFilesRetentionDays)*24*time.Hour, screenshotSweepBatch)
	if err != nil {
		return err
	}
	var errs []error
	for runID, keys := range due {
		var failed error
		for _, key := range keys {
			failed = errors.Join(failed, deleteObject(ctx, s.scfg.Workspaces, key))
		}
		if failed == nil {
			failed = store.MarkSandboxDesktopRunFilesDeleted(ctx, runID)
		}
		if failed != nil {
			errs = append(errs, failed)
		}
	}
	return errors.Join(errs...)
}
