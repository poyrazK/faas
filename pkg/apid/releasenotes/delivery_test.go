package releasenotes_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/releasenotes"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261229180000
func TestDeliveryStaysSmall(t *testing.T) {
	long := strings.Repeat("ü", api.ReleaseNotesSubjectMaxBytes/2)
	notes := api.ReleaseNotes{App: "shop", CommitsKnown: true, TotalCommits: 400, Changes: api.ReleaseDiff{Summary: strings.Repeat("new code, ", 200)},
		Summary: &api.ReleaseNotesSummary{State: api.ReleaseNotesSummaryReady, Text: strings.Repeat("x", api.ReleaseNotesSummaryMaxBytes)}}
	for i := range api.ReleaseNotesMaxCommits {
		c := api.ReleaseNotesCommit{SHA: fmt.Sprintf("%040d", i), Subject: long, Author: long}
		if i < 5 {
			c.PullRequest = i + 1
			notes.PullRequests = append(notes.PullRequests, api.ReleaseNotesPullRequest{Number: i + 1, Title: long, Author: long})
		}
		notes.Commits = append(notes.Commits, c)
	}
	app, d := state.App{ID: "a", Slug: "shop"}, state.Deployment{ID: "d", Revision: 2, DeployedBy: long + long + long}
	notice := releasenotes.Notice(notes, app, d, "https://console.example.com/x")
	raw, err := json.Marshal(notice)
	if err != nil {
		t.Fatal(err)
	}
	// release_approval_events_payload_check allows 8192 bytes as jsonb text.
	if len(raw) > 7000 || len(notice.Notes.Items) != api.ReleaseNotesNoticeItemsMax || notice.Notes.More != 400-api.ReleaseNotesNoticeItemsMax {
		t.Fatalf("notice of %d bytes with %d items and %d more", len(raw), len(notice.Notes.Items), notice.Notes.More)
	}
	payload := releasenotes.WebhookPayload(notes, app, d)
	if len(payload.Commits) != api.ReleaseNotesWebhookCommitsMax || payload.TotalCommits != 400 || !strings.Contains(payload.Markdown, "300 older commits are not listed") {
		t.Fatalf("payload with %d of %d commits:\n%.200s", len(payload.Commits), payload.TotalCommits, payload.Markdown)
	}
	if len(notes.Commits) != api.ReleaseNotesMaxCommits {
		t.Fatal("the payload cut the caller's notes")
	}
}

func TestDeliveryGivesUp(t *testing.T) {
	now, total := time.Now(), time.Duration(0)
	for attempts := 1; ; attempts++ {
		at, retry := releasenotes.RetryFailedAt(attempts, now)
		if !retry {
			if attempts != api.ReleaseNotesSendFailuresMax || total < 10*time.Hour || total > 24*time.Hour {
				t.Fatalf("gave up after %d tries and %s", attempts, total)
			}
			return
		}
		if wait := at.Sub(now); wait < time.Minute || wait > time.Hour {
			t.Fatalf("try %d waits %s", attempts, wait)
		}
		total += at.Sub(now)
	}
}

func TestDeliveryWaitsForGitHub(t *testing.T) {
	now := time.Now()
	down := api.ReleaseNotes{CommitsNote: releasenotes.GitHubUnavailable}
	if at, retry := releasenotes.RetryAt(down, 1, now); !retry || at.Sub(now) != time.Minute {
		t.Fatalf("first try: %v %v", at.Sub(now), retry)
	}
	if _, retry := releasenotes.RetryAt(down, api.ReleaseNotesSendAttemptsMax, now); retry {
		t.Fatal("the last try must send without the commits")
	}
	if _, retry := releasenotes.RetryAt(api.ReleaseNotes{CommitsNote: "there is no earlier release to compare with"}, 1, now); retry {
		t.Fatal("a lasting reason is not worth a retry")
	}
	if note := releasenotes.Final(down).CommitsNote; strings.Contains(note, "try again") {
		t.Fatalf("sent note = %q", note)
	}
}
