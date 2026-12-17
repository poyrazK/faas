package state

import (
	"context"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

type PreviewReleaseLookupStore interface {
	FindPreviewReleases(ctx context.Context, parentIDs []string, repository, commitSHA string, limit int) ([]string, error)
	PreviewReleaseWasReused(ctx context.Context, deploymentID, head string) (bool, error)
}

// Include reused deployments alongside immutable build history. Current pins
// remain readable when they were recorded before reuse history was retained.
func (s *PgStore) FindPreviewReleases(ctx context.Context, parentIDs []string, repository, commitSHA string, limit int) ([]string, error) {
	codeload, git := previewReleaseSourceURLs(repository, commitSHA)
	codeloadPrefix, gitPrefix := previewReleaseSourceURLs(repository, "")
	rows, err := s.pool.Query(ctx, `
		select d.id::text
		from apps parent
		join apps preview on preview.preview_of_slug=parent.slug and preview.account_id=parent.account_id
		  and preview.org_id is not distinct from parent.org_id and preview.project_id is not distinct from parent.project_id
		join deployments d on d.app_id=preview.id and d.pr_number is not distinct from preview.preview_pr_number
		where parent.id=any($1::uuid[]) and parent.status<>'deleted'
		  and preview.status<>'deleted' and d.kind='preview' and d.scope='default' and d.deleted_at is null
		  and (d.pr_number is not null or (preview.slug ~ '^repo-preview-[0-9a-f]{20}$' and preview.visibility = 'internal'))
		  and case when d.commit_sha=$2 then lower(d.source_url) in ($3,$4)
		  else lower(d.source_url) in ($6 || d.commit_sha, $7 || d.commit_sha) and (exists (
		    select 1 from pr_preview_reused_releases r where r.deployment_id=d.id and r.pr_head_sha=$2
		  ) or exists (
		    select 1 from pr_preview_sets p
		    where p.account_id=parent.account_id and lower(p.repo_full_name)=lower($8)
		      and p.pr_number=preview.preview_pr_number and p.closed_at is null and p.setup_error is null
		      and p.commit_sha=$2 and p.member_pins_head=$2 and p.member_app_ids @> array[preview.id::text]
		      and d.commit_sha=p.member_pins->>preview.id::text
		      and d.id=(select latest.id from deployments latest
		                where latest.app_id=preview.id and latest.kind='preview' and latest.commit_sha=d.commit_sha
		                order by latest.created_at desc, latest.id desc limit 1)
		  )) end
		order by d.created_at desc, d.id
		limit $5`, parentIDs, commitSHA, codeload, git, limit, codeloadPrefix, gitPrefix, repository)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (m *MemStore) FindPreviewReleases(_ context.Context, parentIDs []string, repository, commitSHA string, limit int) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	parents := make(map[string]App, len(parentIDs))
	for _, id := range parentIDs {
		if parent, ok := m.apps[id]; ok && parent.Status != AppDeleted {
			parents[parent.Slug] = parent
		}
	}
	pinned := make(map[string]string)
	for _, set := range m.previewSets {
		if set.Closed || set.SetupError != "" || set.CommitSHA != commitSHA || !strings.EqualFold(set.RepoFullName, repository) {
			continue
		}
		for id, sha := range set.copyForRead().MemberCommitSHAs {
			if sha != commitSHA && slices.Contains(set.MemberAppIDs, id) {
				pinned[id] = m.previewDeploymentForCommitLocked(id, sha).ID
			}
		}
	}
	var matches []Deployment
	for _, dep := range m.deployments {
		_, reused := m.previewReusedHeads[dep.ID][commitSHA]
		if dep.Kind != DeploymentKindPreview || dep.Scope != "default" || dep.CommitSHA != commitSHA && pinned[dep.AppID] != dep.ID && !reused ||
			dep.DeletedAt != nil {
			continue
		}
		codeload, git := previewReleaseSourceURLs(repository, dep.CommitSHA)
		src := strings.ToLower(dep.SourceURL)
		if src != codeload && src != git {
			continue
		}
		preview := m.apps[dep.AppID]
		parent, ok := parents[preview.PreviewOfSlug]
		if dep.PRNumber == 0 && (!api.ValidRepositoryPreviewSlug(preview.Slug) || preview.Visibility != api.AppVisibilityInternal) {
			continue
		}
		if ok && preview.Status != AppDeleted && preview.PreviewPrNumber == dep.PRNumber && preview.AccountID == parent.AccountID &&
			preview.OrgID == parent.OrgID && preview.ProjectID == parent.ProjectID {
			matches = append(matches, dep)
		}
	}
	slices.SortFunc(matches, func(a, b Deployment) int {
		if order := b.CreatedAt.Compare(a.CreatedAt); order != 0 {
			return order
		}
		return strings.Compare(a.ID, b.ID)
	})
	ids := make([]string, 0, min(limit, len(matches)))
	for _, dep := range matches[:min(limit, len(matches))] {
		ids = append(ids, dep.ID)
	}
	return ids, nil
}

func (s *PgStore) PreviewReleaseWasReused(ctx context.Context, deploymentID, head string) (bool, error) {
	var reused bool
	err := s.pool.QueryRow(ctx, `select exists (
		select 1 from pr_preview_reused_releases where deployment_id = $1::uuid and pr_head_sha = $2
	)`, deploymentID, head).Scan(&reused)
	return reused, err
}

func (m *MemStore) PreviewReleaseWasReused(_ context.Context, deploymentID, head string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, reused := m.previewReusedHeads[deploymentID][head]
	return reused, nil
}

func previewReleaseSourceURLs(repo, commit string) (string, string) {
	repo = strings.ToLower(repo)
	return "https://codeload.github.com/" + repo + "/tar.gz/" + commit, "github://" + repo + "@" + commit
}
