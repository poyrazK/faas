package main

import (
	"context"
	"errors"
	"fmt"
	"io"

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
func renderFirstGitCandidates(w io.Writer, candidates []api.FirstGitWorkloadCandidate, base, checkPath, source string) {
	_, _ = fmt.Fprintln(w, "This repository has several apps. Choose one with --source-root:")
	for _, c := range candidates {
		_, _ = fmt.Fprintf(w, "  %s\n    %s\n", firstGitCandidateLabel(c), firstGitReplanCommand(base, checkPath, c.SourceRoot, source))
	}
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

// firstGitReplanCommand re-plans the same review with one candidate. Flags
// come before the source: gregale preview first run stops parsing flags at
// its first positional.
func firstGitReplanCommand(base, checkPath, root, source string) string {
	if checkPath != "" {
		base += " --check-path " + safetext.ShellSingleQuote(terminalSafe(checkPath))
	}
	base += " --source-root " + safetext.ShellSingleQuote(terminalSafe(root))
	return base + " " + safetext.ShellSingleQuote(terminalSafe(source))
}
