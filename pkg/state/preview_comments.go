package state

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ErrPreviewCommentsFull means the link or the pull request has as many
// comments as it may have.
var ErrPreviewCommentsFull = errors.New("state: too many preview comments")

// PreviewCommentLink lets a reviewer comment on one release of a preview
// (ADR-20270101170000). AppID is the production app, PreviewAppID the
// release's own. Author is empty on an external link.
type PreviewCommentLink struct {
	ID, AppID, AccountID, PreviewAppID, DeploymentID string
	PullRequest                                      int
	TokenDigest                                      string
	External                                         bool
	Author, CreatedBy                                string
	// CreatedByAccountID is who made the link; it ends when they may no
	// longer use the app.
	CreatedByAccountID   string
	CreatedAt, ExpiresAt time.Time
}

// PreviewCommentPlace is where a note points: X and Y are the place inside
// the element, in hundredths of a percent.
type PreviewCommentPlace struct {
	Page, Selector, ElementText string
	X, Y, ViewportWidth         int
}

// PreviewComment is one note. Attempts identifies the claim of its pull
// request comment.
type PreviewComment struct {
	ID, AppID, AccountID, DeploymentID, LinkID string
	PullRequest                                int
	CommitSHA                                  string
	PreviewCommentPlace
	Body, Author string
	External     bool
	State        string
	ResolvedBy   string
	ResolvedAt   *time.Time
	GitHubDue    bool
	GitHubURL    string
	Attempts     int64
	// ChangedAt is when the note was written, resolved or opened again.
	CreatedAt, ChangedAt time.Time
}

// PreviewCommentGate is what the gateway needs: it checks links and takes the
// notes of their reviewers.
type PreviewCommentGate interface {
	// AuthorizePreviewCommentLink is ErrNotFound unless the link is for this
	// release, is not expired, its preview still serves and its maker may
	// still use the app.
	AuthorizePreviewCommentLink(ctx context.Context, previewAppID, deploymentID, digest string, now time.Time) (PreviewCommentLink, error)
	// CreatePreviewComment is ErrPreviewCommentsFull past the limits.
	CreatePreviewComment(ctx context.Context, link PreviewCommentLink, place PreviewCommentPlace, author, body string, now time.Time) (PreviewComment, error)
	// PreviewComments lists the newest first; pullRequest 0 and an empty
	// state match all.
	PreviewComments(ctx context.Context, appID string, pullRequest int, commentState string, limit int) ([]PreviewComment, error)
}

// PreviewCommentStore keeps the links and the notes.
type PreviewCommentStore interface {
	PreviewCommentGate
	CreatePreviewCommentLink(ctx context.Context, l PreviewCommentLink, now time.Time) (PreviewCommentLink, error)
	// DeletePreviewCommentLinks ends the links of a pull request, or of every
	// one when pullRequest is 0.
	DeletePreviewCommentLinks(ctx context.Context, appID string, pullRequest int) (int, error)
	DeleteExpiredPreviewCommentLinks(ctx context.Context, before time.Time) (int, error)
	DeleteOldPreviewComments(ctx context.Context, before time.Time) (int, error)
	PreviewComment(ctx context.Context, appID, id string) (PreviewComment, error)
	// SetPreviewCommentState is ErrNotFound when the note is in the state
	// already.
	SetPreviewCommentState(ctx context.Context, appID, id, commentState, actor string, now time.Time) (PreviewComment, error)
	// ClaimPreviewComments claims notes the pull request does not show yet, at
	// most perApp of one app.
	ClaimPreviewComments(ctx context.Context, now, leasedUntil time.Time, limit, perApp int) ([]PreviewComment, error)
	// FinishPreviewCommentGitHub records a claimed note's comment; due says to
	// try again at next.
	FinishPreviewCommentGitHub(ctx context.Context, c PreviewComment, due bool, next time.Time) error
}

var (
	_ PreviewCommentStore = (*PgStore)(nil)
	_ PreviewCommentStore = (*MemStore)(nil)
)

func previewCommentLink(row sqlc.PreviewCommentLink) PreviewCommentLink {
	return PreviewCommentLink{ID: pgUUIDString(row.ID), AppID: pgUUIDString(row.AppID), AccountID: pgUUIDString(row.AccountID), PreviewAppID: pgUUIDString(row.PreviewAppID),
		DeploymentID: pgUUIDString(row.DeploymentID), PullRequest: int(row.PrNumber), TokenDigest: row.TokenDigest, External: row.External, Author: row.Author,
		CreatedBy: row.CreatedBy, CreatedByAccountID: pgUUIDString(row.CreatedByAccountID), CreatedAt: row.CreatedAt.Time.UTC(), ExpiresAt: row.ExpiresAt.Time.UTC()}
}

func previewComment(row sqlc.PreviewComment) PreviewComment {
	out := PreviewComment{ID: pgUUIDString(row.ID), AppID: pgUUIDString(row.AppID), AccountID: pgUUIDString(row.AccountID), PullRequest: int(row.PrNumber), CommitSHA: row.CommitSha,
		PreviewCommentPlace: PreviewCommentPlace{Page: row.Page, Selector: row.Selector, ElementText: row.ElementText, X: int(row.X), Y: int(row.Y), ViewportWidth: int(row.ViewportWidth)},
		Body:                row.Body, Author: row.Author, External: row.External, State: row.State, ResolvedBy: row.ResolvedBy, ResolvedAt: optionalTimestamptz(row.ResolvedAt),
		GitHubDue: row.GithubDue, GitHubURL: row.GithubUrl, Attempts: row.Attempts, CreatedAt: row.CreatedAt.Time.UTC(), ChangedAt: row.ChangedAt.Time.UTC()}
	if row.DeploymentID.Valid {
		out.DeploymentID = pgUUIDString(row.DeploymentID)
	}
	if row.LinkID.Valid {
		out.LinkID = pgUUIDString(row.LinkID)
	}
	return out
}

func previewComments(rows []sqlc.PreviewComment, err error) ([]PreviewComment, error) {
	if err != nil {
		return nil, fmt.Errorf("state: read preview comments: %w", err)
	}
	out := make([]PreviewComment, 0, len(rows))
	for _, row := range rows {
		out = append(out, previewComment(row))
	}
	return out, nil
}

func (s *PgStore) CreatePreviewCommentLink(ctx context.Context, l PreviewCommentLink, now time.Time) (PreviewCommentLink, error) {
	ids, err := previewTestUUIDs(l.AppID, l.AccountID, l.DeploymentID, l.CreatedByAccountID)
	if err != nil {
		return PreviewCommentLink{}, err
	}
	row, err := sqlc.New().CreatePreviewCommentLink(ctx, s.pool, sqlc.CreatePreviewCommentLinkParams{AppID: ids[0], AccountID: ids[1], DeploymentID: ids[2],
		PrNumber: int32(l.PullRequest), TokenDigest: l.TokenDigest, External: l.External, Author: l.Author, CreatedBy: l.CreatedBy, CreatedByAccountID: ids[3], Now: pgTime(now), ExpiresAt: pgTime(l.ExpiresAt)})
	if err != nil {
		return PreviewCommentLink{}, fmt.Errorf("state: create preview comment link: %w", mapErr(err))
	}
	return previewCommentLink(row), nil
}

func (s *PgStore) DeletePreviewCommentLinks(ctx context.Context, appID string, pullRequest int) (int, error) {
	app, err := parsePgUUID(appID)
	if err != nil {
		return 0, ErrNotFound
	}
	n, err := sqlc.New().DeletePreviewCommentLinks(ctx, s.pool, sqlc.DeletePreviewCommentLinksParams{AppID: app, PrNumber: int32(pullRequest)})
	if err != nil {
		return 0, fmt.Errorf("state: delete preview comment links: %w", err)
	}
	return int(n), nil
}

func (s *PgStore) DeleteExpiredPreviewCommentLinks(ctx context.Context, before time.Time) (int, error) {
	n, err := sqlc.New().DeleteExpiredPreviewCommentLinks(ctx, s.pool, pgTime(before))
	if err != nil {
		return 0, fmt.Errorf("state: delete expired preview comment links: %w", err)
	}
	return int(n), nil
}

func (s *PgStore) DeleteOldPreviewComments(ctx context.Context, before time.Time) (int, error) {
	n, err := sqlc.New().DeleteOldPreviewComments(ctx, s.pool, pgTime(before))
	if err != nil {
		return 0, fmt.Errorf("state: delete old preview comments: %w", err)
	}
	return int(n), nil
}

func (s *PgStore) AuthorizePreviewCommentLink(ctx context.Context, previewAppID, deploymentID, digest string, now time.Time) (PreviewCommentLink, error) {
	ids, err := previewTestUUIDs(previewAppID, deploymentID)
	if err != nil {
		return PreviewCommentLink{}, err
	}
	row, err := sqlc.New().AuthorizePreviewCommentLink(ctx, s.pool, sqlc.AuthorizePreviewCommentLinkParams{PreviewAppID: ids[0], DeploymentID: ids[1], TokenDigest: digest, Now: pgTime(now)})
	if err != nil {
		return PreviewCommentLink{}, mapErr(err)
	}
	return previewCommentLink(row), nil
}

func (s *PgStore) CreatePreviewComment(ctx context.Context, link PreviewCommentLink, place PreviewCommentPlace, author, body string, now time.Time) (PreviewComment, error) {
	id, err := parsePgUUID(link.ID)
	if err != nil {
		return PreviewComment{}, ErrNotFound
	}
	row, err := sqlc.New().CreatePreviewComment(ctx, s.pool, sqlc.CreatePreviewCommentParams{LinkID: id, Page: place.Page, Selector: place.Selector, ElementText: place.ElementText,
		X: int32(place.X), Y: int32(place.Y), ViewportWidth: int32(place.ViewportWidth), Body: body, Author: author, Now: pgTime(now),
		MaxLink: api.PreviewCommentsPerLinkMax, MaxPullRequest: api.PreviewCommentsPerPullRequestMax})
	if err = mapErr(err); errors.Is(err, ErrNotFound) {
		return PreviewComment{}, ErrPreviewCommentsFull
	}
	if err != nil {
		return PreviewComment{}, fmt.Errorf("state: create preview comment: %w", err)
	}
	return previewComment(row), nil
}

func (s *PgStore) PreviewComments(ctx context.Context, appID string, pullRequest int, commentState string, limit int) ([]PreviewComment, error) {
	app, err := parsePgUUID(appID)
	if err != nil {
		return nil, ErrNotFound
	}
	return previewComments(sqlc.New().ListPreviewComments(ctx, s.pool, sqlc.ListPreviewCommentsParams{AppID: app, PrNumber: int32(pullRequest), State: commentState, MaxRows: int32(limit)}))
}

func (s *PgStore) PreviewComment(ctx context.Context, appID, id string) (PreviewComment, error) {
	ids, err := previewTestUUIDs(appID, id)
	if err != nil {
		return PreviewComment{}, err
	}
	row, err := sqlc.New().GetPreviewComment(ctx, s.pool, sqlc.GetPreviewCommentParams{AppID: ids[0], ID: ids[1]})
	if err != nil {
		return PreviewComment{}, mapErr(err)
	}
	return previewComment(row), nil
}

func (s *PgStore) SetPreviewCommentState(ctx context.Context, appID, id, commentState, actor string, now time.Time) (PreviewComment, error) {
	ids, err := previewTestUUIDs(appID, id)
	if err != nil {
		return PreviewComment{}, err
	}
	arg := sqlc.SetPreviewCommentStateParams{AppID: ids[0], ID: ids[1], State: commentState, Now: pgTime(now)}
	if commentState == api.PreviewCommentResolved {
		arg.ResolvedBy, arg.ResolvedAt = actor, pgTime(now)
	}
	row, err := sqlc.New().SetPreviewCommentState(ctx, s.pool, arg)
	if err != nil {
		return PreviewComment{}, mapErr(err)
	}
	return previewComment(row), nil
}

func (s *PgStore) ClaimPreviewComments(ctx context.Context, now, leasedUntil time.Time, limit, perApp int) ([]PreviewComment, error) {
	return previewComments(sqlc.New().ClaimPreviewComments(ctx, s.pool, sqlc.ClaimPreviewCommentsParams{LeasedUntil: pgTime(leasedUntil), Now: pgTime(now), MaxRows: int32(limit), MaxApp: int64(perApp)}))
}

func (s *PgStore) FinishPreviewCommentGitHub(ctx context.Context, c PreviewComment, due bool, next time.Time) error {
	id, err := parsePgUUID(c.ID)
	if err != nil {
		return ErrNotFound
	}
	return previewTestRow(sqlc.New().FinishPreviewCommentGitHub(ctx, s.pool, sqlc.FinishPreviewCommentGitHubParams{ID: id, Due: due, GithubUrl: c.GitHubURL, NextAttemptAt: pgTime(next), Attempts: c.Attempts}))
}

type memPreviewComment struct {
	PreviewComment
	nextAttemptAt time.Time
}

func (m *MemStore) CreatePreviewCommentLink(_ context.Context, l PreviewCommentLink, now time.Time) (PreviewCommentLink, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.deployments[l.DeploymentID]
	if !ok {
		return PreviewCommentLink{}, ErrNotFound
	}
	l.ID, l.PreviewAppID, l.CreatedAt = uuid.NewString(), d.AppID, now.UTC()
	if m.previewCommentLinks == nil {
		m.previewCommentLinks = map[string]PreviewCommentLink{}
	}
	m.previewCommentLinks[l.ID] = l
	return l, nil
}

func (m *MemStore) DeletePreviewCommentLinks(_ context.Context, appID string, pullRequest int) (int, error) {
	return m.deletePreviewCommentLinks(func(l PreviewCommentLink) bool {
		return l.AppID == appID && (pullRequest == 0 || l.PullRequest == pullRequest)
	}), nil
}

func (m *MemStore) DeleteExpiredPreviewCommentLinks(_ context.Context, before time.Time) (int, error) {
	return m.deletePreviewCommentLinks(func(l PreviewCommentLink) bool { return l.ExpiresAt.Before(before) }), nil
}

func (m *MemStore) deletePreviewCommentLinks(match func(PreviewCommentLink) bool) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	deleted := 0
	for id, l := range m.previewCommentLinks {
		if !match(l) {
			continue
		}
		delete(m.previewCommentLinks, id)
		deleted++
		for _, c := range m.previewComments {
			if c.LinkID == id {
				c.LinkID = ""
			}
		}
	}
	return deleted
}

func (m *MemStore) AuthorizePreviewCommentLink(_ context.Context, previewAppID, deploymentID, digest string, now time.Time) (PreviewCommentLink, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, p := m.deployments[deploymentID], m.apps[previewAppID]
	for _, l := range m.previewCommentLinks {
		if l.TokenDigest != digest || l.DeploymentID != deploymentID || l.PreviewAppID != previewAppID || !l.ExpiresAt.After(now) ||
			d.Status != DeployLive || d.DeletedAt != nil || p.Status == AppDeleted || m.apps[l.AppID].Status == AppDeleted ||
			p.ID != l.AppID && p.PreviewPrState != PreviewPrStateOpen || p.PreviewExpiresAt != nil && !p.PreviewExpiresAt.After(now) ||
			!m.mayUseAppLocked(m.apps[l.AppID], l.CreatedByAccountID) {
			continue
		}
		return l, nil
	}
	return PreviewCommentLink{}, ErrNotFound
}

// mayUseAppLocked reports whether account owns app, or is a member of the
// organization app belongs to.
func (m *MemStore) mayUseAppLocked(app App, account string) bool {
	org, shared := m.orgs[app.OrgID]
	if !shared || org.Personal {
		return app.AccountID == account
	}
	mem, ok := m.memberships[orgAccountKey{OrgID: org.ID, AccountID: account}]
	return ok && mem.RemovedAt == nil
}

func (m *MemStore) CreatePreviewComment(_ context.Context, link PreviewCommentLink, place PreviewCommentPlace, author, body string, now time.Time) (PreviewComment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ofLink, ofPullRequest := 0, 0
	for _, c := range m.previewComments {
		if c.LinkID == link.ID {
			ofLink++
		}
		if c.AppID == link.AppID && c.PullRequest == link.PullRequest {
			ofPullRequest++
		}
	}
	if _, ok := m.previewCommentLinks[link.ID]; !ok || ofLink >= api.PreviewCommentsPerLinkMax || ofPullRequest >= api.PreviewCommentsPerPullRequestMax {
		return PreviewComment{}, ErrPreviewCommentsFull
	}
	c := PreviewComment{ID: uuid.NewString(), AppID: link.AppID, AccountID: link.AccountID, DeploymentID: link.DeploymentID, LinkID: link.ID, PullRequest: link.PullRequest,
		CommitSHA: m.deployments[link.DeploymentID].CommitSHA, PreviewCommentPlace: place, Body: body, Author: author, External: link.External, State: api.PreviewCommentOpen,
		GitHubDue: true, CreatedAt: now.UTC(), ChangedAt: now.UTC()}
	if m.previewComments == nil {
		m.previewComments = map[string]*memPreviewComment{}
	}
	m.previewComments[c.ID] = &memPreviewComment{PreviewComment: c, nextAttemptAt: now}
	return c, nil
}

func (m *MemStore) PreviewComments(_ context.Context, appID string, pullRequest int, commentState string, limit int) ([]PreviewComment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []PreviewComment{}
	for _, c := range m.previewComments {
		if c.AppID == appID && (pullRequest == 0 || c.PullRequest == pullRequest) && (commentState == "" || c.State == commentState) {
			out = append(out, c.PreviewComment)
		}
	}
	slices.SortFunc(out, func(a, b PreviewComment) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), cmp.Compare(b.ID, a.ID))
	})
	return out[:min(len(out), limit)], nil
}

func (m *MemStore) PreviewComment(_ context.Context, appID, id string) (PreviewComment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.previewComments[id]
	if c == nil || c.AppID != appID {
		return PreviewComment{}, ErrNotFound
	}
	return c.PreviewComment, nil
}

func (m *MemStore) SetPreviewCommentState(_ context.Context, appID, id, commentState, actor string, now time.Time) (PreviewComment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.previewComments[id]
	if c == nil || c.AppID != appID || c.State == commentState {
		return PreviewComment{}, ErrNotFound
	}
	c.State, c.ResolvedBy, c.ResolvedAt = commentState, "", nil
	if at := now.UTC(); commentState == api.PreviewCommentResolved {
		c.ResolvedBy, c.ResolvedAt = actor, &at
	}
	c.GitHubDue, c.nextAttemptAt, c.ChangedAt = true, now, now.UTC()
	c.Attempts++
	return c.PreviewComment, nil
}

func (m *MemStore) ClaimPreviewComments(_ context.Context, now, leasedUntil time.Time, limit, perApp int) ([]PreviewComment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	due := slices.SortedFunc(maps.Values(m.previewComments), func(a, b *memPreviewComment) int {
		return cmp.Or(a.nextAttemptAt.Compare(b.nextAttemptAt), cmp.Compare(a.ID, b.ID))
	})
	out, ofApp := []PreviewComment{}, map[string]int{}
	for _, c := range due {
		if !c.GitHubDue || c.nextAttemptAt.After(now) || len(out) == limit || ofApp[c.AppID] == perApp {
			continue
		}
		ofApp[c.AppID]++
		c.Attempts++
		c.nextAttemptAt = leasedUntil
		out = append(out, c.PreviewComment)
	}
	return out, nil
}

func (m *MemStore) FinishPreviewCommentGitHub(_ context.Context, c PreviewComment, due bool, next time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	held := m.previewComments[c.ID]
	if held == nil || held.Attempts != c.Attempts {
		return ErrNotFound
	}
	held.GitHubDue, held.GitHubURL, held.nextAttemptAt = due, c.GitHubURL, next
	return nil
}

func (m *MemStore) DeleteOldPreviewComments(_ context.Context, before time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	held := len(m.previewComments)
	maps.DeleteFunc(m.previewComments, func(_ string, c *memPreviewComment) bool { return c.CreatedAt.Before(before) })
	return held - len(m.previewComments), nil
}
