package previewregression

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSetChangesBindsTheExactRebuildsAndOmitsCommandArguments(t *testing.T) {
	commit := strings.Repeat("a", 40)
	last := Release{DeploymentID: strings.Repeat("1", 32), CommitSHA: commit, Revision: 2}
	first := Release{DeploymentID: strings.Repeat("2", 32), CommitSHA: commit, Revision: 3}
	r := Result{Preview: "pr-42-shop", PRNumber: 42, Outcome: Confirmed, LastPassing: &last, FirstFailing: &first}
	diff := api.ReleaseDiff{
		App: r.Preview, From: &api.ReleaseDiffSide{DeploymentID: last.DeploymentID, Commit: commit, PRNumber: 42, Revision: 2},
		To: api.ReleaseDiffSide{DeploymentID: first.DeploymentID, Commit: commit, PRNumber: 42, Revision: 3},
		Code: api.ReleaseDiffCode{FromCommit: commit, ToCommit: commit, Changed: true, ImageChanged: true,
			CompareURL: "https://github.com/octo/shop/compare/" + commit + "..." + commit},
		Runtime: []api.ReleaseDiffField{{Field: "entrypoint", From: "old-private-argument", To: "new-private-argument"}},
	}
	r.SetChanges(diff)
	raw, err := json.Marshal(r.ReleaseDiff)
	if err != nil {
		t.Fatal(err)
	}
	if r.ReleaseDiff.Status != "available" || !r.ReleaseDiff.Code.ImageChanged || r.ReleaseDiff.Code.CompareURL != "" ||
		!strings.Contains(string(raw), "Runtime setting changed · entrypoint") || strings.Contains(string(raw), "private-argument") {
		t.Fatalf("projected changes = %s", raw)
	}
	diff.To.DeploymentID = strings.Repeat("3", 32)
	r.SetChanges(diff)
	if r.ReleaseDiff.Status != "unavailable" || r.ReleaseDiff.Code != nil || r.ReleaseDiff.ToDeploymentID != first.DeploymentID {
		t.Fatalf("accepted a different deployment of the same commit: %+v", r.ReleaseDiff)
	}
}
