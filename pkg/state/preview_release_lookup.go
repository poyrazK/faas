package state

import (
	"context"
	"slices"
	"strings"
)

type PreviewReleaseLookupStore interface {
	FindPreviewReleases(ctx context.Context, parentIDs []string, repository, commitSHA string, limit int) ([]string, error)
}

// Look up immutable deployment history. The current PR set advances on every
// push, so it cannot answer historical source queries.
func (s *PgStore) FindPreviewReleases(ctx context.Context, parentIDs []string, repository, commitSHA string, limit int) ([]string, error) {
	codeload, git := previewReleaseSourceURLs(repository, commitSHA)
	rows, err := s.pool.Query(ctx, `
		select d.id::text
		from apps parent
		join apps preview on preview.preview_of_slug=parent.slug and preview.account_id=parent.account_id
		  and preview.org_id is not distinct from parent.org_id and preview.project_id is not distinct from parent.project_id
		join deployments d on d.app_id=preview.id and d.pr_number=preview.preview_pr_number
		where parent.id=any($1::uuid[]) and parent.status<>'deleted'
		  and preview.status<>'deleted' and d.kind='preview' and d.scope='default' and d.deleted_at is null
		  and d.commit_sha=$2 and lower(d.source_url) in ($3,$4)
		order by d.created_at desc, d.id
		limit $5`, parentIDs, commitSHA, codeload, git, limit)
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
	codeload, git := previewReleaseSourceURLs(repository, commitSHA)
	var matches []Deployment
	for _, dep := range m.deployments {
		if dep.Kind != DeploymentKindPreview || dep.Scope != "default" || dep.CommitSHA != commitSHA ||
			dep.DeletedAt != nil {
			continue
		}
		src := strings.ToLower(dep.SourceURL)
		if src != codeload && src != git {
			continue
		}
		preview := m.apps[dep.AppID]
		parent, ok := parents[preview.PreviewOfSlug]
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

func previewReleaseSourceURLs(repo, commit string) (string, string) {
	repo = strings.ToLower(repo)
	return "https://codeload.github.com/" + repo + "/tar.gz/" + commit, "github://" + repo + "@" + commit
}
