package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
)

type browserFixSubmission struct {
	workspacePath string
	workspace     browserRepairWorkspace
	pass          browserRepairPass
}

func browserFixSubmissionCommand(preview, checkID, commit string) string {
	return "gregale preview fix submit " + preview + " --browser-check " + checkID + " --fix-commit " + commit
}

func submitBrowserRepair(ctx context.Context, client *api.Client, preview, path, checkID, commit, expected, approval string) (previewFixSubmission, error) {
	id, err := uuid.Parse(checkID)
	if err != nil || !api.ValidDeploymentResponseCheckID(checkID) || !api.ValidPreviewAppSlug(preview) {
		return previewFixSubmission{}, errors.New("supply the root preview slug and exact failed browser check ID")
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return previewFixSubmission{}, err
	}
	workspace, err := openBrowserRepairWorkspace(ctx, browserRepairOptions{preview: preview, checkID: id.String(), path: path, checkFix: true})
	if err != nil {
		return previewFixSubmission{}, err
	}
	pass, err := readBrowserRepairPass(path, workspace)
	if err != nil {
		return previewFixSubmission{}, err
	}
	fresh, err := resolveBrowserRepairWorkspace(ctx, client,
		browserRepairOptions{preview: preview, checkID: id.String(), repairApp: workspace.RepairApp})
	if err != nil {
		return previewFixSubmission{}, err
	}
	if fresh.Check.CommitSHA != workspace.Check.CommitSHA || fresh.Check.Spec != workspace.Check.Spec ||
		fresh.Check.SpecSHA256 != pass.SpecSHA256 || !slices.Equal(fresh.Check.Workloads, workspace.Check.Workloads) {
		return previewFixSubmission{}, errors.New("the local pass does not match the recorded browser run")
	}
	for i, workload := range fresh.Workloads {
		if workload.SourceRoot != workspace.Workloads[i].SourceRoot {
			return previewFixSubmission{}, errors.New("the local pass does not match the recorded workload source directories")
		}
	}
	repair := fresh.repairWorkload()
	if repair.CommitSHA != fresh.Check.CommitSHA {
		return previewFixSubmission{}, errors.New("submit a browser repair for a workload checked out at the recorded PR head")
	}
	root := browserRepairWorkloadDir(path, repair.ParentApp)
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil || resolved != root {
		return previewFixSubmission{}, errors.New("restore the recorded repair checkout inside the prepared workspace")
	}
	target := previewrepro.FixSubmissionTarget{Repository: fresh.Check.Repository, PRNumber: repair.PRNumber,
		Preview: preview, FailedDeploymentID: repair.DeploymentID, FailedCommitSHA: fresh.Check.CommitSHA,
		RecordedHeadSHA: fresh.Check.CommitSHA, ReviewURL: previewrepro.BrowserRepairURL(previewrepro.DashboardHost(client.BaseURL()), preview, fresh.Check)}
	browser := &browserFixSubmission{workspacePath: path, workspace: fresh, pass: pass}
	return submitResolvedPreviewFix(ctx, client, target, root, commit, expected, approval, false, browser)
}

func (b browserFixSubmission) validateCommit(ctx context.Context, root, commit string) error {
	raw, err := previewCheckoutGitCommand(ctx, root, "rev-parse", "--verify", commit+"^{tree}").Output()
	if err != nil || strings.TrimSpace(string(raw)) != b.pass.SourceTree {
		return errors.New("the fix commit differs from the locally tested source. Rerun --check-fix in the repair workspace")
	}
	base := b.workspace.Check.CommitSHA
	changed, err := previewCheckoutGitCommand(ctx, root, "diff", "--no-renames", "--no-ext-diff", "--name-only", "-z", base, commit, "--").Output()
	if err != nil {
		return errors.New("could not determine the paths changed by the committed browser repair")
	}
	repair := b.workspace.repairWorkload()
	if len(changed) == 0 {
		return errors.New("the browser repair commit has no source changes")
	}
	for path := range strings.SplitSeq(strings.TrimSuffix(string(changed), "\x00"), "\x00") {
		if path == b.workspace.Check.Spec || !inBrowserRepairSource(path, repair.SourceRoot) {
			return fmt.Errorf("the tested repair must stay inside %s and keep the recorded Playwright spec", repair.SourceRoot)
		}
		for _, workload := range b.workspace.Workloads {
			if workload.ParentApp != repair.ParentApp && inBrowserRepairSource(path, workload.SourceRoot) {
				return fmt.Errorf("the fix would change the pinned workload %s", workload.ParentApp)
			}
		}
	}
	return nil
}

func inBrowserRepairSource(path, sourceRoot string) bool {
	return sourceRoot == "." || strings.HasPrefix(path, sourceRoot+"/")
}
