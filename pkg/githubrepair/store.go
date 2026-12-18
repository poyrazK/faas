// Package githubrepair tracks repair requests from authenticated GitHub comments.
package githubrepair

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const Lifetime = 7 * 24 * time.Hour

type Comment struct {
	InstallationID int64
	RepositoryID   int64
	PRNumber       int
	CommentID      int64
	Repository     string
	AuthorID       int64
	AuthorLogin    string
}

type Request struct {
	Comment
	Target
	Plan       json.RawMessage
	LastNotice string
	CreatedAt  time.Time
	LeaseUntil time.Time
}

type Target struct {
	AppID     string
	AttemptID string
}

type Store struct {
	pool *pgxpool.Pool
}

func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

func (s *Store) Enqueue(ctx context.Context, c Comment) error {
	_, err := s.pool.Exec(ctx, `
		insert into github_repair_requests (installation_id, repository_id, pr_number, comment_id, repository, author_id, author_login)
		values ($1,$2,$3,$4,$5,$6,$7)
		on conflict (installation_id, repository_id, comment_id) do nothing`,
		c.InstallationID, c.RepositoryID, c.PRNumber, c.CommentID, c.Repository, c.AuthorID, c.AuthorLogin)
	return err
}

// TargetForComment requires a single saved abort for the recorded PR candidate
// and today's app binding. Multiple apps or attempts are intentionally ambiguous.
func (s *Store) TargetForComment(ctx context.Context, c Comment) (Target, error) {
	var target Target
	rows, err := s.pool.Query(ctx, `
		select a.id::text, r.attempt_id
		  from pr_preview_production_reviews p
		  join apps a on a.id=p.app_id and a.account_id=p.account_id and a.org_id is not distinct from p.org_id
		  join deployments d on d.id=p.candidate_deployment_id and d.app_id=a.id
		  join deployment_promotion_receipts r on r.app_id=a.id and r.deployment_id=d.id and r.scope='default'
		  join saved_preview_rollout_transitions t on t.app_id=r.app_id and t.attempt_id=r.attempt_id and t.rollout_state='aborted'
		 where p.installation_id=$1 and p.repository_id=$2 and p.pr_number=$3 and lower(p.repository)=lower($4)
		   and a.deleted_at is null and a.status<>'deleted' and a.github_install_id=p.installation_id
		   and a.github_repo_id=p.repository_id and a.github_install_binding_id=p.binding_id
		   and lower(a.github_repo_full_name)=lower(p.repository) and a.github_production_branch=p.production_branch
		   and d.kind='github' and d.scope='default' and d.commit_sha=p.merge_commit_sha
		   and r.serving_verification ? 'staged_preview_check_id'
		   and r.serving_verification->'comparison_canary'->>'status'='failed'
		   and not exists (
		       select 1 from pr_preview_production_reviews other
		        where other.app_id=p.app_id and other.candidate_deployment_id=p.candidate_deployment_id and other.id<>p.id
		   )
		 limit 2`, c.InstallationID, c.RepositoryID, c.PRNumber, c.Repository)
	if err != nil {
		return target, err
	}
	defer rows.Close()
	if !rows.Next() {
		return target, rows.Err()
	}
	if err := rows.Scan(&target.AppID, &target.AttemptID); err != nil {
		return Target{}, err
	}
	if rows.Next() {
		return Target{}, nil
	}
	return target, rows.Err()
}

func (s *Store) Claim(ctx context.Context) (Request, error) {
	var r Request
	err := s.pool.QueryRow(ctx, `
		with due as (
		  select installation_id, repository_id, comment_id
		    from github_repair_requests
		   where next_attempt_at<=now() and (lease_until is null or lease_until<=now())
		   order by next_attempt_at, installation_id, repository_id, comment_id
		   limit 1 for update skip locked
		)
		update github_repair_requests r set lease_until=clock_timestamp()+interval '90 seconds'
		  from due where (r.installation_id,r.repository_id,r.comment_id)=(due.installation_id,due.repository_id,due.comment_id)
		returning r.installation_id,r.repository_id,r.pr_number,r.comment_id,r.repository,r.author_id,r.author_login,
		  coalesce(r.app_id::text,''),coalesce(r.attempt_id,''),r.plan,coalesce(r.last_notice,''),r.created_at,r.lease_until`).
		Scan(&r.InstallationID, &r.RepositoryID, &r.PRNumber, &r.CommentID, &r.Repository, &r.AuthorID, &r.AuthorLogin,
			&r.AppID, &r.AttemptID, &r.Plan, &r.LastNotice, &r.CreatedAt, &r.LeaseUntil)
	return r, err
}

// Pin saves the authorized plan before the patch queue is touched. A retry
// after an interrupted enqueue can only submit these same pinned inputs.
func (s *Store) Pin(ctx context.Context, r Request, target Target, plan json.RawMessage) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		update github_repair_requests set app_id=$5::uuid, attempt_id=$6, plan=$7::jsonb
		 where installation_id=$1 and repository_id=$2 and comment_id=$3 and lease_until=$4
		   and lease_until>now() and app_id is null`,
		r.InstallationID, r.RepositoryID, r.CommentID, r.LeaseUntil, target.AppID, target.AttemptID, plan)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "github_repair_requests_selected_pr" {
		return false, nil
	}
	return tag.RowsAffected() == 1, err
}

func (s *Store) CompletePass(ctx context.Context, r Request, notice string, again bool) error {
	tag, err := s.pool.Exec(ctx, `
		update github_repair_requests
		   set last_notice=nullif($5,''), lease_until=null,
		       next_attempt_at=case when $6 then clock_timestamp()+interval '15 seconds' end
		 where installation_id=$1 and repository_id=$2 and comment_id=$3 and lease_until=$4 and lease_until>now()`,
		r.InstallationID, r.RepositoryID, r.CommentID, r.LeaseUntil, notice, again)
	if err == nil && tag.RowsAffected() != 1 {
		return errors.New("GitHub repair request lease changed")
	}
	return err
}

func (s *Store) PreviewDeployment(ctx context.Context, target Target, review string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
		select coalesce(repair_preview_verified_deployment_id::text,'')
		  from deployment_promotion_receipts
		 where app_id=$1::uuid and attempt_id=$2 and repair_submission->>'review_id'=$3`,
		target.AppID, target.AttemptID, review).Scan(&id)
	return id, err
}
