package releasenotes

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubd"
)

const sha = "0123456789abcdef0123456789abcdef0123456"

// adr: 20261225190000
func TestFillNamesPullRequestsAndAuthors(t *testing.T) {
	notes := api.ReleaseNotes{App: "shop"}
	Fill(&notes, "acme/shop", githubd.CommitComparison{Total: 4, Commits: []githubd.ComparedCommit{
		{SHA: sha + "1", Message: "Fix the cart total", Author: "zoe"},
		{SHA: sha + "2", Message: "Add gift cards (#12)\n\nbody", Author: "Ada"},
		{SHA: sha + "3", Message: "Merge pull request #13 from acme/tax\n\nCharge tax\n\nmore", Author: "zoe"},
		{SHA: sha + "4", Message: "Follow up (#12)\u202e", Author: "Ada"},
	}}, []githubd.ComparedCommit{{SHA: sha + "5", Message: "Old one"}})
	if !notes.CommitsKnown || notes.TotalCommits != 4 || len(notes.Commits) != 4 || notes.Commits[0].SHA != sha+"4" {
		t.Fatalf("commits = %+v", notes.Commits)
	}
	if strings.Join(notes.Authors, ",") != "Ada,zoe" {
		t.Errorf("authors = %v", notes.Authors)
	}
	if len(notes.PullRequests) != 2 || notes.PullRequests[0].Number != 12 || notes.PullRequests[1].Title != "Charge tax" ||
		notes.PullRequests[1].URL != "https://github.com/acme/shop/pull/13" {
		t.Errorf("pull requests = %+v", notes.PullRequests)
	}
	if len(notes.RemovedCommits) != 1 || notes.RemovedCommits[0].Subject != "Old one" {
		t.Errorf("removed = %+v", notes.RemovedCommits)
	}
}

func TestFillKeepsTheNewestCommits(t *testing.T) {
	var commits []githubd.ComparedCommit
	for range api.ReleaseNotesMaxCommits + 5 {
		commits = append(commits, githubd.ComparedCommit{SHA: sha + "0", Message: "old"})
	}
	commits[len(commits)-1].Message = "newest"
	var notes api.ReleaseNotes
	Fill(&notes, "acme/shop", githubd.CommitComparison{Total: 900, Commits: commits}, nil)
	if len(notes.Commits) != api.ReleaseNotesMaxCommits || notes.Commits[0].Subject != "newest" || notes.TotalCommits != 900 {
		t.Fatalf("commits = %d, first %q, total %d", len(notes.Commits), notes.Commits[0].Subject, notes.TotalCommits)
	}
}

func TestSummaryInputIsBoundedAndNamesNoAuthor(t *testing.T) {
	var commits []githubd.ComparedCommit
	for range api.ReleaseNotesMaxCommits {
		commits = append(commits, githubd.ComparedCommit{SHA: sha + "0", Message: strings.Repeat("é", 900), Author: "private-person"})
	}
	notes := api.ReleaseNotes{Changes: api.ReleaseDiff{Summary: "new code"}}
	Fill(&notes, "acme/shop", githubd.CommitComparison{Commits: commits}, nil)
	in := SummaryInput(notes)
	if len(in) > api.ReleaseNotesSummaryInputMaxBytes || !strings.HasPrefix(in, "Changes: new code\nCommit: é") {
		t.Fatalf("input is %d bytes: %.40q", len(in), in)
	}
	if strings.Contains(in, "private-person") {
		t.Error("the model input names an author")
	}
}
