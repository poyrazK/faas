// Package releasenotes writes the notes of a release (ADR-20261225190000):
// its commits, pull requests and authors, and an optional AI summary of them.
// It holds no state; apid loads the inputs.
package releasenotes

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubd"
)

// CommitsGone says why GitHub has no comparison for two commits.
const CommitsGone = "GitHub no longer has one of these commits, or the Gregale GitHub App cannot read the repository"

var (
	squashSubject = regexp.MustCompile(`^(.*\S)\s+\(#([1-9][0-9]{0,8})\)$`)
	mergeSubject  = regexp.MustCompile(`^Merge pull request #([1-9][0-9]{0,8}) from \S+$`)
)

// Fill adds the commits of a comparison, and those it removed, to the notes.
func Fill(notes *api.ReleaseNotes, repository string, added githubd.CommitComparison, removed []githubd.ComparedCommit) {
	notes.CommitsKnown, notes.TotalCommits = true, max(added.Total, len(added.Commits))
	seen := map[int]bool{}
	for _, c := range slices.Backward(newest(added.Commits)) {
		commit, pull := Describe(repository, c)
		notes.Commits = append(notes.Commits, commit)
		if commit.Author != "" && !slices.Contains(notes.Authors, commit.Author) {
			notes.Authors = append(notes.Authors, commit.Author)
		}
		if pull.Number != 0 && !seen[pull.Number] {
			seen[pull.Number] = true
			notes.PullRequests = append(notes.PullRequests, pull)
		}
	}
	slices.SortFunc(notes.Authors, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	for _, c := range slices.Backward(newest(removed)) {
		commit, _ := Describe(repository, c)
		notes.RemovedCommits = append(notes.RemovedCommits, commit)
	}
}

// newest keeps the last api.ReleaseNotesMaxCommits of an oldest-first list.
func newest(commits []githubd.ComparedCommit) []githubd.ComparedCommit {
	return commits[max(0, len(commits)-api.ReleaseNotesMaxCommits):]
}

// Describe names a commit and the pull request its message says it merged; the
// number is zero without one.
func Describe(repository string, c githubd.ComparedCommit) (api.ReleaseNotesCommit, api.ReleaseNotesPullRequest) {
	base := "https://github.com/" + repository
	first, rest, _ := strings.Cut(c.Message, "\n")
	commit := api.ReleaseNotesCommit{SHA: c.SHA, Subject: line(first), Author: line(c.Author), URL: base + "/commit/" + c.SHA}
	title := ""
	if m := squashSubject.FindStringSubmatch(commit.Subject); m != nil {
		title, commit.PullRequest = m[1], number(m[2])
	} else if m := mergeSubject.FindStringSubmatch(commit.Subject); m != nil {
		// GitHub writes the pull request's title as the merge commit's body.
		title, commit.PullRequest = commit.Subject, number(m[1])
		if body, _, _ := strings.Cut(strings.TrimSpace(rest), "\n"); line(body) != "" {
			title = line(body)
		}
	}
	if commit.PullRequest == 0 {
		return commit, api.ReleaseNotesPullRequest{}
	}
	return commit, api.ReleaseNotesPullRequest{Number: commit.PullRequest, Title: title, Author: commit.Author,
		URL: base + "/pull/" + strconv.Itoa(commit.PullRequest)}
}

func number(s string) int {
	n, _ := strconv.Atoi(s) // The pattern allows nine digits.
	return n
}

// line is one bounded line without control or invisible characters.
func line(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == utf8.RuneError {
			return ' '
		}
		return r
	}, s))
	if len(s) <= api.ReleaseNotesSubjectMaxBytes {
		return s
	}
	cut := api.ReleaseNotesSubjectMaxBytes
	for !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// SummaryInput is the text the model reads: pull request titles, commit
// subjects and the one-line diff. It names no variable, secret or author.
func SummaryInput(notes api.ReleaseNotes) string {
	var b strings.Builder
	add := func(format string, args ...any) {
		if b.Len() < api.ReleaseNotesSummaryInputMaxBytes-api.ReleaseNotesSubjectMaxBytes-64 {
			fmt.Fprintf(&b, format, args...)
		}
	}
	add("Changes: %s\n", notes.Changes.Summary)
	for _, p := range notes.PullRequests {
		add("Pull request: %s\n", p.Title)
	}
	for _, c := range notes.Commits {
		if c.PullRequest == 0 {
			add("Commit: %s\n", c.Subject)
		}
	}
	for _, c := range notes.RemovedCommits {
		add("Removed commit: %s\n", c.Subject)
	}
	return b.String()
}

// CompareFunc lists the commits head has and base does not.
type CompareFunc func(ctx context.Context, token, repository, base, head string) (githubd.CommitComparison, error)

// GitHubCompare asks GitHub.
func GitHubCompare(ctx context.Context, token, repository, base, head string) (githubd.CommitComparison, error) {
	return githubd.CompareCommits(ctx, githubd.NewHTTPClient(), token, repository, base, head)
}
