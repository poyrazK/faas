package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"reflect"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/deploymentrebuild"
	"github.com/onebox-faas/faas/pkg/safetext"
)

type previewFollowResult struct {
	api.PreviewReleaseLookup
	WatchStatus     string              `json:"watch_status"`
	CheckoutBranch  string              `json:"checkout_branch,omitempty"`
	BuildLogsStatus string              `json:"build_logs_status,omitempty"`
	Resume          previewFollowResume `json:"resume"`
}

type previewFollowResume struct {
	api.PreviewReleaseSelector
	api.PreviewBuildLogCursor
}

func previewFollowSource(q api.PreviewReleaseSelector) (api.PreviewReleaseSelector, string, error) {
	var branch string
	if q.Repository != "" {
		q.Repository = api.NormalizePreviewReleaseRepository(q.Repository)
		if q.Repository == "" {
			return q, "", errors.New("use a GitHub owner/repo or repository URL")
		}
	}
	if q.Repository == "" || q.CommitSHA == "" {
		root, err := gitRootFromCwd(".")
		if err != nil {
			return q, "", errors.New("run from a GitHub checkout or pass --repo and --commit")
		}
		origin, err := gitRemoteOrigin(root)
		if err != nil {
			return q, "", errors.New("the checkout needs a GitHub origin or explicit --repo and --commit")
		}
		owner, repo, err := parseGitRemoteURL(origin)
		if err != nil || owner == "" || repo == "" {
			return q, "", errors.New("the checkout needs a GitHub origin or explicit --repo and --commit")
		}
		localRepo := strings.ToLower(owner + "/" + repo)
		if q.Repository != "" && q.Repository != localRepo {
			return q, "", errors.New("pass --commit for a repository other than this checkout")
		}
		q.Repository = localRepo
		if q.CommitSHA == "" {
			q.CommitSHA, err = resolveHEAD(root)
			if err != nil {
				return q, "", err
			}
			if ref, err := runGitCmd(root, "branch", "--show-current"); err == nil {
				branch = strings.TrimSpace(ref)
			}
		}
	}
	if !q.Valid() {
		return q, "", errors.New("provide a full commit SHA and valid optional app and deployment ID")
	}
	return q, branch, nil
}

func followGitPreview(q api.PreviewReleaseSelector, logs bool, cursor api.PreviewBuildLogCursor, once bool, timeout time.Duration) int {
	q, branch, err := previewFollowSource(q)
	if err != nil {
		return printErr("Select a preview commit", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(signalCtx, timeout)
	defer cancel()
	result := previewFollowResult{Resume: previewFollowResume{PreviewReleaseSelector: q, PreviewBuildLogCursor: cursor}, CheckoutBranch: branch, PreviewReleaseLookup: api.PreviewReleaseLookup{
		Status: "unknown", Repository: q.Repository, CommitSHA: q.CommitSHA,
	}}
	if !jsonOutput && branch != "" {
		PrintProgress(osStdout, "%s · %s · %s", q.Repository, branch, q.CommitSHA)
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	var observed bool
	for ctx.Err() == nil {
		paged := cursor.BuildID != ""
		current, err := client.ResolvePreviewReleaseWithBuildLogs(ctx, q, nil, cursor)
		if err == nil {
			if !current.Matches(q) || result.Preview != nil && current.Preview != nil && !result.Preview.Matches(*current.Preview) {
				return printErr("Could not confirm the exact preview", deploymentrebuild.ErrIdentity)
			}
			var more bool
			previous := result.PreviewReleaseLookup
			if p := current.Preview; p != nil {
				q.App, q.DeploymentID = p.ParentApp, p.DeploymentID
				result.Resume.PreviewReleaseSelector = q
				if logs {
					p.BuildLogs = nil
					if !paged && p.BuildID != "" {
						cursor = api.PreviewBuildLogCursor{BuildID: p.BuildID, AfterSeq: "0"}
						result.Resume.PreviewBuildLogCursor = cursor
					}
					if paged {
						page := p.BuildLogPage
						if page == nil {
							// Older servers may return a snapshot for a cursor request.
							page = &api.PreviewBuildLogPage{BuildID: cursor.BuildID, Status: api.PreviewBuildLogsUnavailable,
								AfterSeq: cursor.AfterSeq, NextAfterSeq: cursor.AfterSeq}
							p.BuildLogPage = page
						}
						if !p.MatchesBuildLogCursor(cursor) {
							return printErr("Could not confirm the build log page", deploymentrebuild.ErrIdentity)
						}
						if page.Status == api.PreviewBuildLogsUnavailable && result.BuildLogsStatus != page.Status && !once && !p.Terminal() && !jsonOutput {
							PrintProgress(os.Stderr, "Build logs are unavailable for the selected build.")
						}
						if !emitPreviewBuildLogPage(&result.Resume, page) {
							return 1
						}
						result.BuildLogsStatus, more = page.Status, page.More
						cursor = result.Resume.PreviewBuildLogCursor
						p.BuildLogPage = nil
					}
				}
			}
			if !jsonOutput && (!observed || !reflect.DeepEqual(previous, current)) {
				printPreviewFollow(current, q, logs)
			}
			observed, result.PreviewReleaseLookup = true, current
			if more || !paged && cursor.BuildID != "" {
				continue
			}
			if once || current.Status == api.PreviewReleaseChoose || current.Status == api.PreviewReleaseNotFound ||
				current.Preview != nil && current.Preview.Terminal() {
				logsUnavailable := logs && current.Preview != nil &&
					(result.BuildLogsStatus == api.PreviewBuildLogsUnavailable ||
						current.Preview.Terminal() && result.BuildLogsStatus == "")
				switch {
				case logsUnavailable:
					result.BuildLogsStatus, result.WatchStatus = api.PreviewBuildLogsUnavailable, "logs_unavailable"
					if !jsonOutput {
						PrintProgress(os.Stderr, "Build logs are unavailable for the selected build. Resume with %s", previewFollowCommand(result.Resume, logs))
					}
				case once:
					result.WatchStatus = "snapshot"
				default:
					result.WatchStatus = "complete"
				}
				if jsonOutput && writePreviewFollowSummary(result, logs) != 0 {
					return 1
				}
				if logsUnavailable {
					return 1
				}
				if once || current.Preview != nil && current.Preview.Succeeded() {
					return 0
				}
				return 1
			}
		} else if ctx.Err() == nil && (once || !api.TransientReadError(err)) {
			return printErr("Could not follow the preview", err)
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	result.WatchStatus = "timed_out"
	code := 1
	if signalCtx.Err() != nil {
		result.WatchStatus, code = "interrupted", 130
	}
	if jsonOutput {
		if writePreviewFollowSummary(result, logs) != 0 {
			return 1
		}
	} else {
		PrintProgress(os.Stderr, "Watch %s. Resume with %s", strings.ReplaceAll(result.WatchStatus, "_", " "), previewFollowCommand(result.Resume, logs))
	}
	return code
}

func printPreviewFollow(r api.PreviewReleaseLookup, q api.PreviewReleaseSelector, logs bool) {
	switch r.Status {
	case api.PreviewReleaseWaiting:
		PrintProgress(osStdout, "Waiting for a preview of %s at %s.", r.Repository, r.CommitSHA)
	case api.PreviewReleaseChoose:
		PrintProgress(osStdout, "Choose the preview deployment to follow.")
		for _, choice := range r.Choices {
			selected := q
			selected.App, selected.DeploymentID = choice.App, choice.DeploymentID
			PrintProgress(osStdout, "%s · PR #%d · %s", choice.App, choice.PRNumber, choice.Status)
			PrintProgress(osStdout, "%s", previewFollowCommand(previewFollowResume{PreviewReleaseSelector: selected}, logs))
		}
		if r.More {
			PrintProgress(osStdout, "More previews match. Pass --app to narrow the choices.")
		}
	case api.PreviewReleaseNotFound:
		PrintProgress(osStdout, "The selected preview deployment is unavailable.")
	case api.PreviewReleaseFound:
		printOpenPreview(r.Preview, r.SourceURL)
	}
}

func previewFollowCommand(q previewFollowResume, logs bool) string {
	command := "gregale release follow --preview --repo " + safetext.ShellSingleQuote(q.Repository) + " --commit " + q.CommitSHA
	if q.App != "" {
		command += " --app " + safetext.ShellSingleQuote(q.App)
	}
	if q.DeploymentID != "" {
		command += " --deployment " + q.DeploymentID
	}
	if logs {
		command += " --logs"
		if q.BuildID != "" {
			command += " --build-id " + safetext.ShellSingleQuote(q.BuildID) + " --after-seq " + q.AfterSeq
		}
	}
	return command
}

type previewFollowLogEvent struct {
	Type string `json:"type"`
	api.PreviewBuildLogLine
	Resume previewFollowResume `json:"resume"`
}

func writePreviewFollowSummary(result previewFollowResult, logs bool) int {
	if logs {
		return jsonOut(writeNDJSON([]previewFollowResult{result}))
	}
	return jsonOut(writeJSON(result))
}

func emitPreviewBuildLogPage(resume *previewFollowResume, page *api.PreviewBuildLogPage) bool {
	for _, line := range page.Lines {
		checkpoint := *resume
		checkpoint.AfterSeq = line.Seq
		if jsonOutput {
			event := previewFollowLogEvent{Type: "build_log", PreviewBuildLogLine: line, Resume: checkpoint}
			if jsonOut(writeNDJSON([]previewFollowLogEvent{event})) != 0 {
				return false
			}
		} else {
			text := line.Line
			if line.Truncated {
				text += "…"
			}
			if _, err := fmt.Fprintln(osStdout, text); err != nil {
				printErr("Could not write the build log", err)
				return false
			}
		}
		*resume = checkpoint
	}
	return true
}
