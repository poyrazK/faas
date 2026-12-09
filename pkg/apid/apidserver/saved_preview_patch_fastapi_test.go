//go:build !no_pg

package apidserver_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/repairpatch"
	"github.com/onebox-faas/faas/pkg/state"
)

func runSavedPreviewPatchFixture(ctx context.Context, plan state.PromotionRepairPatchPlan, in api.PromotionRepairPatchRequest, source string) (repairpatch.Result, error) {
	dir, err := os.MkdirTemp("", "gregale-fastapi-patch-")
	if err != nil {
		return repairpatch.Result{}, err
	}
	defer os.RemoveAll(dir)
	makeArchive := func(file, sha string) error {
		cmd := exec.CommandContext(ctx, "git", "archive", "--format=tar.gz", "--prefix=fixture/", sha)
		cmd.Dir = source
		data, err := cmd.Output()
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, file), data, 0600)
	}
	if err := makeArchive("failed.tar.gz", plan.FailedCommit); err != nil {
		return repairpatch.Result{}, err
	}
	if plan.BaseCommit != plan.FailedCommit {
		if err := makeArchive("base.tar.gz", plan.BaseCommit); err != nil {
			return repairpatch.Result{}, err
		}
	}
	if in.Propose {
		if err := makeArchive("passing.tar.gz", plan.PassingCommit); err != nil {
			return repairpatch.Result{}, err
		}
	} else if err := os.WriteFile(filepath.Join(dir, "fix.diff"), []byte(in.Patch), 0600); err != nil {
		return repairpatch.Result{}, err
	}
	fixture := in.Fixture
	if len(fixture) == 0 {
		fixture = json.RawMessage("{}")
	}
	payload, err := json.Marshal(repairpatch.Input{Path: plan.Path, SourceRoot: plan.SourceRoot, FailedTree: plan.FailedTree,
		BaseTree: plan.BaseTree, SameBase: plan.BaseCommit == plan.FailedCommit, ExpectedHTTP: plan.ExpectedHTTP,
		PatchSHA256: plan.PatchSHA256, Fixture: fixture, PassingTree: plan.PassingTree})
	if err != nil {
		return repairpatch.Result{}, err
	}
	python := os.Getenv("GREGALE_TEST_FASTAPI_PYTHON")
	if python == "" {
		python = "python3"
	}
	harness := filepath.Join("pkg", "repairpatch")
	if _, err := os.Stat(filepath.Join(harness, "runner.py")); errors.Is(err, os.ErrNotExist) {
		harness = filepath.Join("..", "..", "repairpatch")
	}
	cmd := exec.CommandContext(ctx, python, filepath.Join(harness, "testdata", "fastapi_fixture.py"), filepath.Join(harness, "runner.py"), dir)
	cmd.Stdin = bytes.NewReader(payload)
	out, err := cmd.CombinedOutput()
	var result repairpatch.Result
	if err != nil {
		return result, errors.New(string(out))
	}
	if err := json.Unmarshal(out, &result); err != nil {
		return result, err
	}
	if result.PublicationSHA256 != "" {
		raw, err := os.ReadFile(filepath.Join(dir, "publication.json"))
		if err != nil {
			return result, err
		}
		result.Changes, err = repairpatch.ReadChanges(raw, result.PublicationSHA256)
		if err != nil {
			return result, err
		}
	}
	if result.GeneratedPatchSHA256 != "" {
		raw, err := os.ReadFile(filepath.Join(dir, "proposal.diff"))
		if err != nil {
			return result, err
		}
		result.GeneratedPatch, err = repairpatch.ReadProposal(raw, result.GeneratedPatchSHA256)
		if err != nil {
			return result, err
		}
	}

	return result, nil
}

func (f *savedPreviewRepairFixture) verifyHostedPatch(t *testing.T, s savedPreviewRepairSurfaces, patch, commit, tree, githubRun string,
	interrupt func(string)) {
	t.Helper()
	args := map[string]any{"app": s.App.Slug, "promotion_attempt_id": s.AttemptID}
	raw, denied := s.MCP(s.WriterKey, "gregale_propose_repair_patch", args)
	var queued api.PromotionRepairPatchRun
	readSavedPreviewRepairJSON(t, raw, &queued)
	if denied || queued.Status != "queued" || queued.ID != githubRun || !api.ValidDeploymentAttemptID(queued.ID) || queued.PatchSHA256 != "" ||
		queued.FailedRequestID != s.FailedRequestID || queued.PassingCommit != f.passingCommit || queued.PassingDeploymentID != s.PassingDeploymentID {
		t.Fatalf("hosted MCP did not queue the proposal from the recorded failure and passing release: %s", raw)
	}
	raw, denied = s.MCP(s.WriterKey, "gregale_propose_repair_patch", args)
	var replay api.PromotionRepairPatchRun
	readSavedPreviewRepairJSON(t, raw, &replay)
	if denied || replay.ID != queued.ID {
		t.Fatalf("start retry opened a different run: %s", raw)
	}
	raw, err := s.CLI(s.WriterKey, "release", "repair", "--app", s.App.Slug, "--from-promotion", s.AttemptID, "--propose")
	readSavedPreviewRepairJSON(t, raw, &replay)
	if err != nil || replay.ID != queued.ID {
		t.Fatalf("CLI did not recover the same MCP proposal: %s (%v)", raw, err)
	}
	interrupt(queued.ID)
	lookup := map[string]any{"app": s.App.Slug, "promotion_attempt_id": s.AttemptID, "run_id": queued.ID}
	raw, denied = s.MCP(s.ReaderKey, "gregale_get_repair_patch", lookup)
	var proof api.PromotionRepairPatchRun
	readSavedPreviewRepairJSON(t, raw, &proof)
	patch += "\n"
	digest := sha256.Sum256([]byte(patch))
	if denied || proof.Status != "verified" || proof.ID != queued.ID || proof.TestedSourceTree != tree ||
		proof.PublicationExpiresAt == nil || proof.BaselineHTTP != 503 || proof.FixedHTTP != 200 || proof.PassingCommit != queued.PassingCommit || proof.PatchSHA256 != hex.EncodeToString(digest[:]) {
		t.Fatalf("unexpected proof after resuming the isolated FastAPI patch: %s", raw)
	}
	if _, denied = s.MCP(s.OutsiderKey, "gregale_get_repair_patch", lookup); !denied {
		t.Fatal("a different account could recover the patch run")
	}
	raw, err = s.CLI(s.ReaderKey, "release", "repair", "--app", s.App.Slug, "--from-promotion", s.AttemptID, "--patch-run", queued.ID)
	readSavedPreviewRepairJSON(t, raw, &replay)
	if err != nil || !reflect.DeepEqual(replay, proof) {
		t.Fatalf("CLI recovered a different hosted proof: %s (%v)", raw, err)
	}
	raw, denied = s.MCP(s.WriterKey, "gregale_get_repair_patch", lookup)
	var handoff struct {
		Review *savedPreviewRepairToolRef `json:"review"`
	}
	readSavedPreviewRepairJSON(t, raw, &handoff)
	if denied || handoff.Review == nil || handoff.Review.Tool != "gregale_review_repair_patch" ||
		handoff.Review.Arguments["run_id"] != queued.ID {
		t.Fatalf("verified proposal did not link to review: %s", raw)
	}

	lookup["branch"] = savedPreviewRepairBranch
	lookup["fix_commit"] = commit
	wrongTree := strings.Repeat("d", 40)
	f.advertisedTree.Store(&wrongTree)
	if raw, denied := s.MCP(s.WriterKey, "gregale_review_repair_patch", lookup); !denied || !bytes.Contains(raw, []byte("pushed tree")) {
		t.Fatalf("review accepted a pushed tree that was never checked: %s", raw)
	}
	f.advertisedTree.Store(nil)
	delete(lookup, "branch")
	delete(lookup, "fix_commit")
	f.productionMoved.Store(true)
	if raw, denied := s.MCP(s.WriterKey, "gregale_review_repair_patch", lookup); !denied || !bytes.Contains(raw, []byte("production base changed")) {
		t.Fatalf("review accepted a verified run against an outdated base: %s", raw)
	}
	f.productionMoved.Store(false)
	raw, denied = s.MCP(s.WriterKey, handoff.Review.Tool, handoff.Review.Arguments)
	var review api.PromotionRepairSubmission
	readSavedPreviewRepairJSON(t, raw, &review)
	if denied || review.Status != api.RepairSubmissionReview || review.ValidationRunID != queued.ID || review.TestedSourceTree != tree ||
		!review.PublishBranch || review.Patch != patch || review.BaseCommit != f.failedCommit ||
		review.Branch != "gregale/repair/"+queued.ID || review.FixCommit != "" || f.branchWrites.Load() != 0 {
		t.Fatalf("review did not retain the exact diff, base and unpushed Git tree: %s", raw)
	}
	raw, err = s.CLI(s.WriterKey, "release", "submit-fix", "--app", s.App.Slug, "--from-promotion", s.AttemptID, "--patch-run", queued.ID)
	var cliReview api.PromotionRepairSubmission
	readSavedPreviewRepairJSON(t, raw, &cliReview)
	if err != nil || cliReview.ReviewID != review.ReviewID || cliReview.Patch != patch {
		t.Fatalf("CLI did not recover the same hosted review: %s (%v)", raw, err)
	}
	t.Logf("Resumed generated FastAPI repair proposal %s. GET /catalog changed from 503 to 200 on tree %s. CLI and MCP reviewed the same unpushed patch; both a different pushed tree and a stale production base were refused.", queued.ID, tree)
}
