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
	SandboxDesktopRunKeepsFiles(ctx context.Context, runID string) (bool, error)
	KeepSandboxDesktopRunFilesInFolder(ctx context.Context, runID string) error
	LostSandboxDesktopRunFiles(ctx context.Context, age time.Duration, limit int) ([]agentstore.LostSandboxDesktopRunFiles, error)
	ExpiredSandboxDesktopRunFiles(ctx context.Context, retention time.Duration, limit int) (map[string][]string, error)
	MarkSandboxDesktopRunFilesDeleted(ctx context.Context, runID string) error
}

const (
	// desktopRunPrepareAttempts bounds the tries at making a run's output
	// folder, desktopRunPrepareRetry apart: the session may be resuming.
	desktopRunPrepareAttempts = 3
	desktopRunPrepareRetry    = time.Second
	// lostDesktopRunFilesAge is how long after a run ended the sweep deletes
	// what an unfinished collect of it stored: no collect still runs then.
	lostDesktopRunFilesAge = time.Hour
	// lostDesktopRunFilesBatch bounds the runs of one sweep, as each may have
	// SandboxDesktopRunFilesMax files.
	lostDesktopRunFilesBatch = 10
)

var errDesktopGone = errors.New("the desktop ended first")

// prepareDesktopRunFiles makes the run's output folder before its first
// action. Without it the run goes on, and its model is no longer told that the
// browser downloads there: it makes the folder and moves the files itself.
func (s *Sandboxes) prepareDesktopRunFiles(ctx context.Context, work *desktopRunWork) {
	op := api.SandboxDesktopRunFilesPrepare
	if work.run.FilesMode == api.SandboxDesktopRunFilesDownloads {
		op = api.SandboxDesktopRunFilesPrepareDownloads
	}
	var err error
	for attempt := range desktopRunPrepareAttempts {
		key := op
		if attempt > 0 {
			time.Sleep(desktopRunPrepareRetry)
			key = fmt.Sprintf("%s:%d", op, attempt+1)
		}
		if _, _, err = s.desktopRunFilesAction(ctx, work, op, key); err == nil {
			return
		}
		s.log.Warn("agentd: make a desktop run's output folder", "run_id", work.run.ID, "attempt", attempt+1, "err", err)
		if errors.Is(err, errDesktopGone) {
			return
		}
	}
	store, ok := work.store.(desktopRunFileStore)
	if !ok || work.run.FilesMode != api.SandboxDesktopRunFilesDownloads {
		return
	}
	if err := store.KeepSandboxDesktopRunFilesInFolder(ctx, work.run.ID); err != nil {
		s.log.Warn("agentd: record that a desktop run's downloads are not kept", "run_id", work.run.ID, "err", err)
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
	if ended || len(files.Kept) == 0 {
		return
	}
	// Cancelled, or ended with its session, while the files were stored: no
	// run lists them. But another worker may have ended the run with this same
	// action's files, and then they stay.
	if listed, err := store.SandboxDesktopRunKeepsFiles(ctx, work.run.ID); err != nil || listed {
		if err != nil {
			s.log.Warn("agentd: read a desktop run's files", "run_id", work.run.ID, "err", err)
		}
		return
	}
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
	output, actionID, err := s.desktopRunFilesAction(ctx, work, api.SandboxDesktopRunFilesCollect, api.SandboxDesktopRunFilesCollect)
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

// desktopRunFilesAction runs one desktop_run_files operation, once per run
// and key, and answers its output and the action's ID. Unlike the model's own
// actions, its failure is not the run's.
func (s *Sandboxes) desktopRunFilesAction(ctx context.Context, work *desktopRunWork, op, key string) ([]byte, string, error) {
	claim := work.as.ss.claim
	key = "run:" + work.run.ID + ":files:" + key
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
	if errors.Is(err, agentstore.ErrNotFound) || errors.Is(err, agentstore.ErrSandboxNotLive) {
		return nil, "", errDesktopGone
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
// after the runs ended. The runs still list them. It also deletes what a
// collect stored for a run that ended without its answer.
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
	return errors.Join(append(errs, s.sweepLostDesktopRunFiles(ctx, store))...)
}

// sweepLostDesktopRunFiles deletes the files of runs that ended while a
// collect was storing them: cancelled, or with a desktop or a replica that
// went away. Nothing recorded which were stored, so every key the collect may
// have used goes.
func (s *Sandboxes) sweepLostDesktopRunFiles(ctx context.Context, store desktopRunFileStore) error {
	lost, err := store.LostSandboxDesktopRunFiles(ctx, lostDesktopRunFilesAge, lostDesktopRunFilesBatch)
	if err != nil {
		return err
	}
	var errs []error
	for _, l := range lost {
		var failed error
		for n := 1; n <= api.SandboxDesktopRunFilesMax; n++ {
			failed = errors.Join(failed, deleteObject(ctx, s.scfg.Workspaces, storagekey.SandboxRunFile(l.AccountID, l.SessionID, l.ActionID, n)))
		}
		if failed == nil {
			failed = store.MarkSandboxDesktopRunFilesDeleted(ctx, l.RunID)
		}
		errs = append(errs, failed)
	}
	return errors.Join(errs...)
}
