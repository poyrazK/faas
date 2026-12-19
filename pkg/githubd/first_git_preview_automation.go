package githubd

import (
	"context"
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubscope"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *Service) firstGitPreviewEnrollments(ctx context.Context, installation int64, repo string, pr int) ([]state.FirstGitPreviewEnrollment, error) {
	if s.Reconcile == nil {
		return nil, nil
	}
	store, ok := s.Reconcile.Store.(state.FirstGitPreviewAutomationStore)
	if !ok {
		return nil, nil
	}
	return store.FirstGitPreviewEnrollments(ctx, installation, repo, pr)
}

func (s *Service) firstGitPreviewRepositories(ctx context.Context, installation int64, repo string) ([]state.FirstGitPreviewRepository, error) {
	if s.Reconcile == nil {
		return nil, nil
	}
	store, ok := s.Reconcile.Store.(state.FirstGitPreviewAutomationStore)
	if !ok {
		return nil, nil
	}
	return store.FirstGitPreviewRepositories(ctx, installation, repo)
}

func (s *Service) firstGitPreviewTarget(ctx context.Context, ev PullRequestEvent, repositoryPreview bool) (pullRequestTarget, bool, error) {
	var target pullRequestTarget
	if s.eventAccountID != "" {
		ctx = githubscope.WithAccount(ctx, s.eventAccountID)
	}
	var e state.FirstGitPreviewEnrollment
	if repositoryPreview {
		repositories, err := s.firstGitPreviewRepositories(ctx, ev.Installation.ID, ev.Repository.FullName)
		if err != nil {
			return target, false, err
		}
		for _, repo := range repositories {
			if repo.RepositoryID != ev.Repository.ID ||
				ev.Action != PullRequestActionClosed && repo.BaseBranch != ev.PullRequest.Base.Ref {
				continue
			}
			if e.ParentID != "" {
				return target, true, fmt.Errorf("githubd: ambiguous private repository preview enrollment")
			}
			e = state.FirstGitPreviewEnrollment{AccountID: repo.AccountID, ParentID: repo.ParentID, RepoID: repo.RepositoryID}
		}
		if e.ParentID == "" {
			return target, false, nil
		}
	} else {
		enrollments, err := s.firstGitPreviewEnrollments(ctx, ev.Installation.ID, ev.Repository.FullName, ev.Number)
		if err != nil || len(enrollments) == 0 {
			return target, false, err
		}
		if len(enrollments) > 1 {
			return target, true, fmt.Errorf("githubd: ambiguous private PR preview enrollment")
		}
		e = enrollments[0]
	}
	if e.RepoID != ev.Repository.ID {
		return target, true, ErrNoBinding
	}
	parent, err := s.Reconcile.Store.AppByID(ctx, e.ParentID)
	if errors.Is(err, state.ErrNotFound) {
		return target, true, ErrNoBinding
	}
	if err != nil {
		return target, true, err
	}
	if parent.AccountID != e.AccountID || parent.ProjectID != "" || parent.Status != state.AppActive ||
		(parent.Visibility != api.AppVisibilityInternal && parent.Visibility != api.AppVisibilityPublic) {
		return target, true, ErrNoBinding
	}
	install, err := installForAccount(ctx, s.Installs, e.AccountID, ev.Installation.ID)
	if errors.Is(err, state.ErrNotFound) {
		return target, true, ErrNoBinding
	}
	if err != nil {
		return target, true, err
	}
	if install.InstallationID != ev.Installation.ID || install.AccountID != e.AccountID {
		return target, true, ErrNoBinding
	}
	target = pullRequestTarget{
		binding: state.GitHubBinding{AccountID: e.AccountID, AppID: parent.ID, InstallID: ev.Installation.ID,
			RepoFullName: ev.Repository.FullName, RepoID: ev.Repository.ID},
		install: install, parent: parent, firstPreview: true, repositoryPreview: repositoryPreview, policy: state.DefaultGitHubDeployPolicy("", e.AccountID),
	}
	if !s.previewsAllowed(s.capabilitySubject(ctx, e.AccountID, parent.OrgID)) {
		target.previewsOff = "PR previews are not enabled for this account."
	}
	return target, true, nil
}
