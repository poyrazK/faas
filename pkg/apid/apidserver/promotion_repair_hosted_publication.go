package apidserver

import (
	"context"
	"crypto/sha1" // #nosec G505 -- Git blob object IDs use SHA-1.
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/repairpatch"
	"github.com/onebox-faas/faas/pkg/state"
	"golang.org/x/sync/errgroup"
)

func isHostedRepairReport(report api.RepairSubmissionReport) bool {
	return report.ValidationRunID != "" && report.Branch == "" && report.FixCommit == ""
}

func (s *server) repairSubmissionView(ctx context.Context, sub repairSubmissionContext, plan state.PromotionRepairSubmissionPlan) api.PromotionRepairSubmission {
	if plan.PublishBranch {
		if store, ok := s.store.(state.PromotionRepairPatchStore); ok {
			if publication, err := store.ReadRepairPatchPublication(ctx, sub.receipt, plan.ValidationRunID); err == nil {
				plan.Patch = publication.Patch
			}
			if id := plan.GitHubRevalidationRunID; id != "" {
				if run, err := store.PromotionRepairPatch(ctx, sub.receipt, id); err == nil {
					plan.Revalidation = &run.PromotionRepairPatchRun
				}
			}
		}
		if plan.Status == api.RepairSubmissionReview && plan.Patch != "" {
			if store, ok := s.store.(state.GitHubRepairRevalidationStore); ok {
				if sourceRun, err := store.GitHubRepairSourceRun(ctx, sub.receipt, plan); err == nil {
					plan.CanRevalidate = canRevalidateGitHubRepair(plan, sourceRun)
				}
			}
		}
	}
	return plan.PromotionRepairSubmission
}

func (s *server) prepareHostedRepairReview(ctx context.Context, sub repairSubmissionContext, git repairSubmissionGitHub, run state.PromotionRepairPatchPlan, plan *state.PromotionRepairSubmissionPlan) *api.Problem {
	store := s.store.(state.PromotionRepairPatchStore)
	publication, problem := repairPatchPublication(ctx, sub, store, run)
	if problem != nil {
		return problem
	}
	branch := "gregale/repair/" + run.ID
	if branch == plan.BaseBranch {
		return repairSubmissionChanged("The hosted repair branch overlaps the production branch.")
	}
	if problem := git.checkRepairBase(ctx, *plan); problem != nil {
		return problem
	}
	reader, ok := s.githubd.(interface {
		GetInstallationAccess(context.Context, string, int64) (githubdgrpc.InstallationAccess, error)
	})
	if !ok {
		return repairSubmissionUnavailable("could not verify GitHub installation permissions")
	}
	access, err := reader.GetInstallationAccess(ctx, sub.app.AccountID, plan.InstallationID)
	if err != nil {
		return repairSubmissionUnavailable("could not verify GitHub installation permissions")
	}
	for _, permission := range []struct{ key, name string }{{"contents", "Contents"}, {"pull_requests", "Pull requests"}} {
		if access.Permissions[permission.key] != "write" {
			return api.NewProblem(http.StatusForbidden, "github_repair_write_required", "GitHub repair permission required",
				"Grant the connected GitHub App "+permission.name+" write access to publish this repair.")
		}
	}
	for _, change := range publication.Changes {
		if strings.HasPrefix(strings.ToLower(change.Path), ".github/workflows/") && access.Permissions["workflows"] != "write" {
			return api.NewProblem(http.StatusForbidden, "github_repair_write_required", "GitHub repair permission required",
				"Grant the connected GitHub App Workflows write access to publish changes to workflow files.")
		}
		plan.Files = append(plan.Files, api.RepairSubmissionFile{Path: change.Path, Additions: change.Additions, Deletions: change.Deletions})
	}
	plan.PublishBranch, plan.Branch = true, branch
	return nil
}

func repairPatchPublication(ctx context.Context, sub repairSubmissionContext, store state.PromotionRepairPatchStore, run state.PromotionRepairPatchPlan) (state.RepairPatchPublication, *api.Problem) {
	publication, err := store.ReadRepairPatchPublication(ctx, sub.receipt, run.ID)
	if errors.Is(err, state.ErrNotFound) {
		return publication, repairSubmissionChanged("No publishable changes are retained for this run. Rerun hosted validation, or submit a pushed commit with the tested Git tree.")
	}
	sum := sha256.Sum256([]byte(publication.Patch))
	if err != nil || len(publication.Changes) == 0 || hex.EncodeToString(sum[:]) != run.PatchSHA256 {
		return publication, repairSubmissionUnavailable("could not read the verified patch publication")
	}
	return publication, nil
}

func (s *server) publishHostedRepair(ctx context.Context, sub repairSubmissionContext, plan state.PromotionRepairSubmissionPlan) (api.PromotionRepairSubmission, *api.Problem) {
	var out api.PromotionRepairSubmission
	if plan.Status != api.RepairSubmissionReview && plan.Status != api.RepairSubmissionPending {
		return out, repairSubmissionChanged("The saved review is not awaiting repair publication.")
	}
	git, problem := s.repairSubmissionGitForPlan(ctx, sub, plan)
	if problem != nil {
		return out, problem
	}
	if plan.Status == api.RepairSubmissionReview {
		if problem := git.checkRepairBase(ctx, plan); problem != nil {
			return out, problem
		}
		if err := sub.store.StartPromotionRepairSubmission(ctx, sub.receipt, plan.ReviewID); err != nil {
			return out, repairSubmissionUnavailable("could not record the approved repair publication")
		}
		plan.Status = api.RepairSubmissionPending
	} else if plan.FixCommit != "" {
		// The draft may already exist after an interrupted request. Reconcile
		// that write before deciding whether the branch needs any further work.
		found, err := git.draft(ctx, plan)
		if err != nil {
			return out, repairSubmissionUnavailable("could not look up the approved repair draft")
		}
		if len(found) > 0 {
			if len(found) != 1 || !matchesRepairSubmissionDraft(found[0], plan) {
				return out, repairSubmissionChanged("The repair branch has a different pull request from the approved submission.")
			}
			return s.recordPublishedRepair(ctx, sub, plan, found[0])
		}
	}
	if problem := git.checkRepairBase(ctx, plan); problem != nil {
		return out, problem
	}
	if problem := s.ensureHostedRepairBranch(ctx, sub, git, &plan); problem != nil {
		return out, problem
	}
	pr, problem := s.findOrPublishRepairDraft(ctx, sub, plan, git)
	if problem != nil {
		return out, problem
	}
	return s.recordPublishedRepair(ctx, sub, plan, pr)
}

func (s *server) ensureHostedRepairBranch(ctx context.Context, sub repairSubmissionContext, git repairSubmissionGitHub, plan *state.PromotionRepairSubmissionPlan) *api.Problem {
	head, err := git.repairRef(ctx, plan.Branch)
	if err != nil {
		return repairSubmissionUnavailable("could not read the approved repair branch")
	}
	if head != "" {
		if head != plan.FixCommit {
			return repairSubmissionChanged("The approved repair branch points to another commit.")
		}
		return nil
	}
	if plan.FixCommit == "" {
		if problem := s.materializeHostedRepairCommit(ctx, sub, git, plan); problem != nil {
			return problem
		}
	}
	if problem := git.checkRepairBase(ctx, *plan); problem != nil {
		return problem
	}
	var created repairGitRef
	ref := "refs/heads/" + plan.Branch
	status, err := git.request(ctx, http.MethodPost, "/git/refs", map[string]string{"ref": ref, "sha": plan.FixCommit}, &created)
	if err == nil && created.matches(ref, plan.FixCommit) {
		return nil
	}
	if status == http.StatusForbidden || status == http.StatusUnauthorized {
		return api.NewProblem(http.StatusForbidden, "github_repair_write_required", "GitHub repair permission required",
			"GitHub refused to create the approved repair branch. Check the installation's write access and repository rules.")
	}
	return repairSubmissionUnavailable("GitHub has not confirmed the repair branch. Resume the same approved publication")
}

func (s *server) materializeHostedRepairCommit(ctx context.Context, sub repairSubmissionContext, git repairSubmissionGitHub, plan *state.PromotionRepairSubmissionPlan) *api.Problem {
	store, ok := s.store.(state.PromotionRepairPatchStore)
	if !ok {
		return repairSubmissionUnavailable("hosted repair validation is unavailable")
	}
	run, err := store.PromotionRepairPatch(ctx, sub.receipt, plan.ValidationRunID)
	if err != nil || run.Status != "verified" || run.BaseCommit != plan.BaseCommit || run.TestedSourceTree != plan.TestedSourceTree ||
		run.BindingID != plan.BindingID || run.InstallationID != plan.InstallationID {
		return repairSubmissionChanged("The verified run must match the approved repair and production base.")
	}
	publication, problem := repairPatchPublication(ctx, sub, store, run)
	if problem != nil {
		return problem
	}
	entries, err := git.repairTreeEntries(ctx, publication.Changes)
	if err != nil {
		return repairSubmissionUnavailable("could not write the verified Git blobs")
	}
	var tree struct {
		SHA string `json:"sha"`
	}
	_, err = git.request(ctx, http.MethodPost, "/git/trees", map[string]any{"base_tree": run.BaseTree, "tree": entries}, &tree)
	if err != nil {
		return repairSubmissionUnavailable("could not recreate the verified Git tree")
	}
	if tree.SHA != plan.TestedSourceTree {
		return repairSubmissionChanged("GitHub reconstructed a different Git tree from the verified run.")
	}
	var commit struct {
		SHA  string `json:"sha"`
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
		Parents []struct {
			SHA string `json:"sha"`
		} `json:"parents"`
	}
	_, err = git.request(ctx, http.MethodPost, "/git/commits", map[string]any{
		"message": "Repair Gregale promotion " + plan.PromotionAttemptID + "\n\n" + repairSubmissionMarker(*plan),
		"tree":    tree.SHA, "parents": []string{plan.BaseCommit},
	}, &commit)
	if err != nil {
		return repairSubmissionUnavailable("could not create the verified repair commit")
	}
	if !api.ValidSourceConfigurationCommit(commit.SHA) || commit.Tree.SHA != tree.SHA ||
		len(commit.Parents) != 1 || commit.Parents[0].SHA != plan.BaseCommit {
		return repairSubmissionChanged("GitHub returned a commit outside the approved tree and base.")
	}
	compareURL := "https://github.com/" + plan.Repository + "/compare/" + plan.BaseCommit + "..." + commit.SHA
	if err := sub.store.RecordPromotionRepairCommit(ctx, sub.receipt, plan.ReviewID, commit.SHA, compareURL); err != nil {
		return repairSubmissionUnavailable("could not checkpoint the approved repair commit")
	}
	plan.FixCommit, plan.CompareURL = commit.SHA, compareURL
	return nil
}

type repairGitRef struct {
	Ref    string `json:"ref"`
	Object struct {
		Type string `json:"type"`
		SHA  string `json:"sha"`
	} `json:"object"`
}

func (r repairGitRef) matches(ref, commit string) bool {
	return r.Ref == ref && r.Object.Type == "commit" && r.Object.SHA == commit && api.ValidSourceConfigurationCommit(commit)
}

func (g repairSubmissionGitHub) repairRef(ctx context.Context, branch string) (string, error) {
	var ref repairGitRef
	status, err := g.request(ctx, http.MethodGet, "/git/ref/heads/"+url.PathEscape(branch), nil, &ref)
	if status == http.StatusNotFound {
		return "", nil
	}
	if err == nil && !ref.matches("refs/heads/"+branch, ref.Object.SHA) {
		err = errors.New("GitHub returned a different repair ref")
	}
	return ref.Object.SHA, err
}

func (g repairSubmissionGitHub) checkRepairBase(ctx context.Context, plan state.PromotionRepairSubmissionPlan) *api.Problem {
	base, err := g.head(ctx, plan.BaseBranch)
	if err != nil {
		return repairSubmissionUnavailable("could not read the bound production branch")
	}
	if base != plan.BaseCommit {
		return repairSubmissionChanged("The production base changed after validation. Verify the patch on the current base and review it again.")
	}
	return nil
}

type repairGitTreeEntry struct {
	Path string  `json:"path"`
	Mode string  `json:"mode"`
	Type string  `json:"type"`
	SHA  *string `json:"sha"`
}

func (g repairSubmissionGitHub) repairTreeEntries(ctx context.Context, changes []repairpatch.Change) ([]repairGitTreeEntry, error) {
	entries := make([]repairGitTreeEntry, len(changes))
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(4)
	for i, change := range changes {
		entries[i] = repairGitTreeEntry{Path: change.Path, Mode: change.Mode, Type: "blob"}
		if change.Content == nil {
			continue
		}
		group.Go(func() error {
			blob, err := base64.StdEncoding.Strict().DecodeString(*change.Content)
			if err != nil {
				return err
			}
			sum := sha1.New() // #nosec G401 -- Required to verify the Git blob object ID.
			_, _ = fmt.Fprintf(sum, "blob %d\x00", len(blob))
			_, _ = sum.Write(blob)
			expected := hex.EncodeToString(sum.Sum(nil))
			var result struct {
				SHA string `json:"sha"`
			}
			if _, err := g.request(groupCtx, http.MethodPost, "/git/blobs", map[string]string{"encoding": "base64", "content": *change.Content}, &result); err != nil {
				return err
			}
			if result.SHA != expected {
				return errors.New("GitHub returned a different repair blob")
			}
			entries[i].SHA = &result.SHA
			return nil
		})
	}
	return entries, group.Wait()
}
