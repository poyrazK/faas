package state

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
)

const previewFeedbackListLimit = 20

type PRPreviewFeedbackStore interface {
	ListPRPreviewFeedback(context.Context, string) (api.PreviewFeedback, error)
	CountOpenPRPreviewFeedback(context.Context, string) (int, error)
	CreatePRPreviewFeedback(context.Context, string, string, api.PreviewFeedbackThread) error
	ResolvePRPreviewFeedback(context.Context, string, string, string, string) error
}

func (s *PgStore) ListPRPreviewFeedback(ctx context.Context, id string) (api.PreviewFeedback, error) {
	out := api.PreviewFeedback{Threads: []api.PreviewFeedbackThread{}}
	rows, err := s.pool.Query(ctx, `
		select id::text, deployment_id::text, commit_sha, path, note, created_at,
		       resolved_at, coalesce(resolved_deployment_id::text, ''), coalesce(resolved_commit_sha, ''),
		       count(*) filter (where resolved_at is null) over (), count(*) over ()
		from pr_preview_feedback where root_app_id = $1::uuid
		order by (resolved_at is null) desc, created_at desc, id desc limit $2`, id, previewFeedbackListLimit)
	if err != nil {
		return api.PreviewFeedback{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var thread api.PreviewFeedbackThread
		var resolution api.PreviewFeedbackResolution
		var resolvedAt *time.Time
		var total int
		if err := rows.Scan(&thread.ID, &thread.DeploymentID, &thread.CommitSHA, &thread.Path, &thread.Note, &thread.CreatedAt,
			&resolvedAt, &resolution.DeploymentID, &resolution.CommitSHA, &out.OpenCount, &total); err != nil {
			return api.PreviewFeedback{}, err
		}
		if resolvedAt != nil {
			resolution.ResolvedAt = *resolvedAt
			thread.Resolution = &resolution
		}
		out.Threads = append(out.Threads, thread)
		out.More = total > previewFeedbackListLimit
	}
	return out, rows.Err()
}

func (s *PgStore) CountOpenPRPreviewFeedback(ctx context.Context, id string) (int, error) {
	var count int
	err := s.pool.QueryRow(ctx, `select count(*) from pr_preview_feedback where root_app_id = $1::uuid and resolved_at is null`, id).Scan(&count)
	return count, err
}

func (s *PgStore) CreatePRPreviewFeedback(ctx context.Context, appID, actor string, thread api.PreviewFeedbackThread) error {
	return s.changePRPreviewFeedback(ctx, appID, thread.DeploymentID, false, func(tx pgx.Tx, commit string) error {
		tag, err := tx.Exec(ctx, `
			insert into pr_preview_feedback (id, root_app_id, deployment_id, commit_sha, path, note, created_by)
			values ($1::uuid,$2::uuid,$3::uuid,$4,$5,$6,$7::uuid)
			on conflict (id) do nothing`, thread.ID, appID, thread.DeploymentID, commit, thread.Path, thread.Note, actor)
		if err != nil || tag.RowsAffected() != 0 {
			return err
		}
		var replay bool
		err = tx.QueryRow(ctx, `
			select exists (select 1 from pr_preview_feedback where id = $1::uuid and root_app_id = $2::uuid
			  and deployment_id = $3::uuid and commit_sha = $4 and path = $5 and note = $6 and created_by = $7::uuid)`,
			thread.ID, appID, thread.DeploymentID, commit, thread.Path, thread.Note, actor).Scan(&replay)
		if err == nil && !replay {
			return ErrConflict
		}
		return err
	})
}

func (s *PgStore) ResolvePRPreviewFeedback(ctx context.Context, appID, actor, threadID, deploymentID string) error {
	return s.changePRPreviewFeedback(ctx, appID, deploymentID, true, func(tx pgx.Tx, commit string) error {
		tag, err := tx.Exec(ctx, `
			update pr_preview_feedback
			set resolved_by = $3::uuid, resolved_at = now(), resolved_deployment_id = $4::uuid, resolved_commit_sha = $5
			where id = $1::uuid and root_app_id = $2::uuid and resolved_at is null`,
			threadID, appID, actor, deploymentID, commit)
		if err != nil || tag.RowsAffected() != 0 {
			return err
		}
		var previous string
		err = tx.QueryRow(ctx, `
			select coalesce(resolved_deployment_id::text,'') from pr_preview_feedback
			where id = $1::uuid and root_app_id = $2::uuid`, threadID, appID).Scan(&previous)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && previous != deploymentID {
			return ErrConflict
		}
		return err
	})
}

// Commit the feedback and its GitHub status refresh together. Resolution
// names the current exact deployment, including same-commit rebuilds.
func (s *PgStore) changePRPreviewFeedback(ctx context.Context, appID, deploymentID string, currentOnly bool, mutate func(pgx.Tx, string) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var commit, head, selectedCommit, latestID string
		err := tx.QueryRow(ctx, `
			select d.commit_sha, p.commit_sha, selected.commit_sha, coalesce(latest.id::text,'') from pr_preview_sets p
			join apps a on a.id = p.root_app_id and a.account_id = p.account_id
			join deployments d on d.id = $2::uuid and d.app_id = a.id
			cross join lateral (
			  select coalesce(case when p.member_pins_head = p.commit_sha then p.member_pins ->> a.id::text end, p.commit_sha) as commit_sha
			) selected
			left join lateral (
			  select newer.id from deployments newer where newer.app_id = a.id and newer.kind = 'preview'
			    and newer.commit_sha = selected.commit_sha
			  order by newer.created_at desc, newer.id desc limit 1
			) latest on true
			where p.root_app_id = $1::uuid and p.closed_at is null and coalesce(p.branch_fallback,'') = ''
			  and p.member_app_ids = array[a.id::text] and p.pr_number = a.preview_pr_number
			  and a.preview_pr_state = 'open' and a.deleted_at is null
			  and (a.preview_expires_at is null or a.preview_expires_at > now())
			  and d.kind = 'preview' and d.status = 'live' and d.deleted_at is null and d.pr_number = p.pr_number
			order by p.updated_at desc limit 1 for update of p`, appID, deploymentID).Scan(&commit, &head, &selectedCommit, &latestID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		if !api.ValidSourceConfigurationCommit(commit) || currentOnly && (commit != head || selectedCommit != head || latestID != deploymentID) {
			return ErrConflict
		}
		if err := mutate(tx, commit); err != nil || latestID == "" || selectedCommit != head {
			return err
		}
		_, err = tx.Exec(ctx, `
			insert into github_check_updates (deployment_id) values ($1::uuid)
			on conflict (deployment_id) do update
			  set generation = github_check_updates.generation + 1, status = 'pending', attempts = 0,
			      next_attempt_at = now(), last_error = '', processed_at = null, updated_at = now()`, latestID)
		return err
	})
}

type memPreviewFeedback struct {
	actor  string
	thread api.PreviewFeedbackThread
}

func (m *MemStore) ListPRPreviewFeedback(_ context.Context, id string) (api.PreviewFeedback, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := api.PreviewFeedback{Threads: []api.PreviewFeedbackThread{}}
	for _, record := range m.previewFeedback[id] {
		out.Threads = append(out.Threads, record.thread)
		if record.thread.Resolution == nil {
			out.OpenCount++
		}
	}
	slices.SortFunc(out.Threads, func(a, b api.PreviewFeedbackThread) int {
		if (a.Resolution == nil) != (b.Resolution == nil) {
			if a.Resolution == nil {
				return -1
			}
			return 1
		}
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), cmp.Compare(b.ID, a.ID))
	})
	if len(out.Threads) > previewFeedbackListLimit {
		out.More = true
		out.Threads = out.Threads[:previewFeedbackListLimit]
	}
	return out, nil
}

func (m *MemStore) CountOpenPRPreviewFeedback(_ context.Context, id string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var count int
	for _, record := range m.previewFeedback[id] {
		if record.thread.Resolution == nil {
			count++
		}
	}
	return count, nil
}

func (m *MemStore) CreatePRPreviewFeedback(_ context.Context, appID, actor string, thread api.PreviewFeedbackThread) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	commit, err := m.previewFeedbackCommitLocked(appID, thread.DeploymentID, false)
	if err != nil {
		return err
	}
	for root, threads := range m.previewFeedback {
		if previous, exists := threads[thread.ID]; exists {
			if root == appID && previous.actor == actor && previous.thread.DeploymentID == thread.DeploymentID &&
				previous.thread.Path == thread.Path && previous.thread.Note == thread.Note {
				return nil
			}
			return ErrConflict
		}
	}
	if m.previewFeedback == nil {
		m.previewFeedback = make(map[string]map[string]memPreviewFeedback)
	}
	if m.previewFeedback[appID] == nil {
		m.previewFeedback[appID] = make(map[string]memPreviewFeedback)
	}
	thread.CommitSHA, thread.CreatedAt, thread.Resolution = commit, time.Now().UTC(), nil
	m.previewFeedback[appID][thread.ID] = memPreviewFeedback{actor: actor, thread: thread}
	return nil
}

func (m *MemStore) ResolvePRPreviewFeedback(_ context.Context, appID, _ string, threadID, deploymentID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	commit, err := m.previewFeedbackCommitLocked(appID, deploymentID, true)
	if err != nil {
		return err
	}
	record, exists := m.previewFeedback[appID][threadID]
	if !exists || record.thread.Resolution != nil && record.thread.Resolution.DeploymentID != deploymentID {
		return ErrConflict
	}
	if record.thread.Resolution == nil {
		record.thread.Resolution = &api.PreviewFeedbackResolution{CommitSHA: commit, DeploymentID: deploymentID, ResolvedAt: time.Now().UTC()}
		m.previewFeedback[appID][threadID] = record
	}
	return nil
}

func (m *MemStore) previewFeedbackCommitLocked(appID, deploymentID string, currentOnly bool) (string, error) {
	app, dep := m.apps[appID], m.deployments[deploymentID]
	if app.PreviewPrState != PreviewPrStateOpen || app.Status == AppDeleted ||
		app.PreviewExpiresAt != nil && !app.PreviewExpiresAt.After(time.Now()) ||
		dep.AppID != appID || dep.Kind != DeploymentKindPreview || dep.DeletedAt != nil || dep.Status != DeployLive ||
		dep.PRNumber != app.PreviewPrNumber || !api.ValidSourceConfigurationCommit(dep.CommitSHA) {
		return "", ErrConflict
	}
	for _, set := range m.previewSets {
		if set.RootAppID != appID || set.Closed || set.BranchFallback != "" || set.PRNumber != dep.PRNumber ||
			len(set.MemberAppIDs) != 1 || set.MemberAppIDs[0] != appID {
			continue
		}
		if currentOnly && (dep.CommitSHA != set.CommitSHA || set.copyForRead().MemberCommit(appID) != set.CommitSHA ||
			m.previewDeploymentForCommitLocked(appID, set.CommitSHA).ID != deploymentID) {
			return "", ErrConflict
		}
		return dep.CommitSHA, nil
	}
	return "", ErrConflict
}
