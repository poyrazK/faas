package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/safetext"
)

// firstGitWorkloadCandidates returns the app directories a first Git plan
// refused to choose between (ADR-20261218222848 §3), or nil.
func firstGitWorkloadCandidates(err error) []api.FirstGitWorkloadCandidate {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.Problem.WorkloadCandidates
	}
	return nil
}

func firstGitFrameworkLabel(framework string) string {
	return frameworkprofile.DisplayName(framework)
}

func firstGitCandidateLabel(c api.FirstGitWorkloadCandidate) string {
	label := fmt.Sprintf("%s · %s", terminalSafe(c.SourceRoot), firstGitFrameworkLabel(c.Framework))
	if c.StartCommand != "" {
		label += " · " + terminalSafe(c.StartCommand)
	}
	return label
}

// renderFirstGitCandidates lists each candidate with the exact command that
// re-plans with it.
func renderFirstGitCandidates(w io.Writer, candidates []api.FirstGitWorkloadCandidate, replan firstGitReplan) {
	_, _ = fmt.Fprintln(w, "This repository has several apps. Choose one with --source-root:")
	for _, c := range candidates {
		replan.root = c.SourceRoot
		_, _ = fmt.Fprintf(w, "  %s\n    %s\n", firstGitCandidateLabel(c), replan.command())
	}
}

// firstGitStartRequired reports a plan refused for want of a trusted start
// command, with the server's best guess ("" when it has none).
func firstGitStartRequired(err error) (string, bool) {
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Problem.StartCommandRequired {
		return apiErr.Problem.SuggestedStartCommand, true
	}
	return "", false
}

// renderFirstGitStartRequired prints the re-plan command that confirms the
// suggested start command, or a placeholder when there is no guess.
func renderFirstGitStartRequired(w io.Writer, suggestion string, replan firstGitReplan) {
	_, _ = fmt.Fprintln(w, "Gregale found no start command it can trust. Confirm one with --start-command:")
	replan.start = suggestion
	if suggestion == "" {
		replan.start = "COMMAND"
	}
	_, _ = fmt.Fprintf(w, "    %s\n", replan.command())
}

// chooseFirstGitCandidate asks which app directory to preview.
func (r *startRunner) chooseFirstGitCandidate(ctx context.Context, candidates []api.FirstGitWorkloadCandidate) (string, error) {
	labels := make([]string, len(candidates))
	for i, c := range candidates {
		labels[i] = firstGitCandidateLabel(c)
	}
	index, err := r.prompt.choose(ctx, "This repository has several apps. Select one to preview", labels, -1)
	if err != nil {
		return "", err
	}
	return candidates[index].SourceRoot, nil
}

// firstGitReplan rebuilds the plan command with one more choice. Flags come
// before the source: gregale preview first run stops parsing flags at its
// first positional.
type firstGitReplan struct {
	base, checkPath, root, start, source string
}

func (r firstGitReplan) command() string {
	command := r.base
	for _, flag := range [][2]string{{"--check-path", r.checkPath}, {"--source-root", r.root}, {"--start-command", r.start}} {
		if flag[1] != "" {
			command += " " + flag[0] + " " + safetext.ShellSingleQuote(terminalSafe(flag[1]))
		}
	}
	return command + " " + safetext.ShellSingleQuote(terminalSafe(r.source))
}

// confirmFirstGitStartCommand asks for the start command to pin, offering the
// server's guess as the default.
func (r *startRunner) confirmFirstGitStartCommand(ctx context.Context, suggestion string) (string, error) {
	_, _ = fmt.Fprintln(r.prompt.writer, "\nGregale found no start command it can trust in this repository.")
	for {
		command, err := r.prompt.text(ctx, "Start command", terminalSafe(suggestion))
		if err != nil {
			return "", err
		}
		if command = strings.TrimSpace(command); command != "" {
			return command, nil
		}
	}
}

// firstGitPinnedNote marks a start command confirmed in the plan rather than
// read from the repository; it becomes the app's start command.
func firstGitPinnedNote(review api.FirstGitPreview) string {
	if review.StartCommandPinned {
		return " (confirmed by you; add it to gregale.yaml as hosting.start to keep it in the repository)"
	}
	return ""
}
