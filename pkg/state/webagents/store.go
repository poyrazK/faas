// Package webagents stores the settings and site pages of web agents that a
// running agent reads without a deploy (ADR-20261223163000 decisions 14 and
// 15). apid is the only writer.
package webagents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/webagents/sqlc"
)

var (
	// ErrNotFound means the app has no settings here, or not that version.
	ErrNotFound = errors.New("webagents: not found")
	// ErrTooManyReads means the account read its sites too often this hour.
	ErrTooManyReads = errors.New("webagents: too many site reads this hour")
)

// Agent is one app's settings and what is known of its site.
type Agent struct {
	// Hosted is set when Gregale deployed the agent itself, from the starter.
	Hosted        bool
	Revision      int64
	Settings      json.RawMessage
	PagesRevision int64
	SiteURL       string
	SiteMore      bool
	SiteReadAt    time.Time // zero when no site was read
	Pages         int
	// SeenRevision and SeenAt say what the running agent last picked up.
	SeenRevision int64
	SeenAt       time.Time
	UpdatedAt    time.Time
	// Services are the services whose actions the agent uses.
	Services []api.WebAgentService
}

// Version is one earlier state of the settings.
type Version struct {
	Revision   int64
	Settings   json.RawMessage
	ReplacedAt time.Time
}

// Page is one page of the agent's site.
type Page struct{ URL, Title, Text string }

// Store reads and writes the tables.
type Store struct {
	pool *pgxpool.Pool
	q    *sqlc.Queries
}

// New returns a store on pool.
func New(pool *pgxpool.Pool) *Store { return &Store{pool: pool, q: sqlc.New()} }

func parseID(id string) (pgtype.UUID, error) {
	var out pgtype.UUID
	if err := out.Scan(id); err != nil {
		return out, fmt.Errorf("webagents: app id: %w", err)
	}
	return out, nil
}

func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// Ensure gives the app settings, which are empty at first, and keeps the ones
// it has.
func (s *Store) Ensure(ctx context.Context, appID string, hosted bool) error {
	id, err := parseID(appID)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return s.ensure(ctx, tx, id, hosted) })
}

func (s *Store) ensure(ctx context.Context, tx pgx.Tx, id pgtype.UUID, hosted bool) error {
	if err := s.q.Ensure(ctx, tx, sqlc.EnsureParams{AppID: id, Hosted: hosted}); err != nil {
		return fmt.Errorf("webagents: ensure: %w", err)
	}
	return nil
}

// Get returns the app's settings.
func (s *Store) Get(ctx context.Context, appID string) (Agent, error) {
	id, err := parseID(appID)
	if err != nil {
		return Agent{}, err
	}
	row, err := s.q.Get(ctx, s.pool, id)
	if err != nil {
		return Agent{}, fmt.Errorf("webagents: get: %w", notFound(err))
	}
	var services []api.WebAgentService
	if err := json.Unmarshal(row.Services, &services); err != nil {
		return Agent{}, fmt.Errorf("webagents: read services: %w", err)
	}
	return Agent{Services: services, Hosted: row.Hosted, Revision: row.Revision, Settings: row.Settings, PagesRevision: row.PagesRevision, SiteURL: row.SiteUrl,
		SiteMore: row.SiteMore, SiteReadAt: row.SiteReadAt.Time, Pages: int(row.Pages), SeenRevision: row.SeenRevision.Int64, SeenAt: row.SeenAt.Time,
		UpdatedAt: row.UpdatedAt.Time}, nil
}

// Change replaces the settings by what change makes of them, one change at a
// time, and keeps the earlier ones. A change that changes nothing is not a
// new version.
func (s *Store) Change(ctx context.Context, appID string, change func(settings json.RawMessage) (json.RawMessage, error)) error {
	id, err := parseID(appID)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.ensure(ctx, tx, id, false); err != nil {
			return err
		}
		return s.change(ctx, tx, id, change)
	})
}

func (s *Store) change(ctx context.Context, tx pgx.Tx, id pgtype.UUID, change func(json.RawMessage) (json.RawMessage, error)) error {
	now, err := s.q.Lock(ctx, tx, id)
	if err != nil {
		return fmt.Errorf("webagents: lock: %w", notFound(err))
	}
	next, err := change(now.Settings)
	if err != nil {
		return err
	}
	if same, err := sameJSON(now.Settings, next); err != nil || same {
		return err
	}
	if err := s.q.SaveVersion(ctx, tx, sqlc.SaveVersionParams{AppID: id, Revision: now.Revision, Settings: now.Settings}); err != nil {
		return fmt.Errorf("webagents: save version: %w", err)
	}
	if err := s.q.SetSettings(ctx, tx, sqlc.SetSettingsParams{AppID: id, Settings: next}); err != nil {
		return fmt.Errorf("webagents: set settings: %w", err)
	}
	if err := s.q.DropOldVersions(ctx, tx, sqlc.DropOldVersionsParams{AppID: id, Revision: now.Revision - api.WebAgentVersionsKept}); err != nil {
		return fmt.Errorf("webagents: drop old versions: %w", err)
	}
	return nil
}

func sameJSON(a, b json.RawMessage) (bool, error) {
	var x, y any
	if err := errors.Join(json.Unmarshal(a, &x), json.Unmarshal(b, &y)); err != nil {
		return false, fmt.Errorf("webagents: settings: %w", err)
	}
	p, err := json.Marshal(x)
	if err != nil {
		return false, err
	}
	q, err := json.Marshal(y)
	return string(p) == string(q), err
}

// Versions returns the earlier settings, latest first.
func (s *Store) Versions(ctx context.Context, appID string) ([]Version, error) {
	id, err := parseID(appID)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.Versions(ctx, s.pool, id)
	if err != nil {
		return nil, fmt.Errorf("webagents: versions: %w", err)
	}
	out := make([]Version, 0, len(rows))
	for _, row := range rows {
		out = append(out, Version{Revision: row.Revision, Settings: row.Settings, ReplacedAt: row.CreatedAt.Time})
	}
	return out, nil
}

// Restore makes an earlier version's settings the current ones, as a new
// revision.
func (s *Store) Restore(ctx context.Context, appID string, revision int64) error {
	id, err := parseID(appID)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		earlier, err := s.q.Version(ctx, tx, sqlc.VersionParams{AppID: id, Revision: revision})
		if err != nil {
			return fmt.Errorf("webagents: version %d: %w", revision, notFound(err))
		}
		return s.change(ctx, tx, id, func(json.RawMessage) (json.RawMessage, error) { return earlier, nil })
	})
}

// Pages returns the pages of the agent's site.
func (s *Store) Pages(ctx context.Context, appID string) ([]Page, error) {
	id, err := parseID(appID)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.Pages(ctx, s.pool, id)
	if err != nil {
		return nil, fmt.Errorf("webagents: pages: %w", err)
	}
	out := make([]Page, 0, len(rows))
	for _, row := range rows {
		out = append(out, Page{URL: row.Url, Title: row.Title, Text: row.Text})
	}
	return out, nil
}

// SetSite replaces the agent's site and its pages. An empty site takes them
// away.
func (s *Store) SetSite(ctx context.Context, appID, site string, more bool, pages []Page) error {
	id, err := parseID(appID)
	if err != nil {
		return err
	}
	add := sqlc.AddPagesParams{AppID: id}
	for _, page := range pages {
		add.Urls, add.Titles, add.Texts = append(add.Urls, page.URL), append(add.Titles, page.Title), append(add.Texts, page.Text)
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := s.q.Lock(ctx, tx, id); err != nil {
			return fmt.Errorf("webagents: lock: %w", notFound(err))
		}
		if err := s.q.DeletePages(ctx, tx, id); err != nil {
			return fmt.Errorf("webagents: delete pages: %w", err)
		}
		if err := s.q.AddPages(ctx, tx, add); err != nil {
			return fmt.Errorf("webagents: add pages: %w", err)
		}
		if err := s.q.SetSite(ctx, tx, sqlc.SetSiteParams{AppID: id, SiteUrl: site, SiteMore: more}); err != nil {
			return fmt.Errorf("webagents: set site: %w", err)
		}
		return nil
	})
}

// TakeRead counts one read of a site against the account's hourly limit.
func (s *Store) TakeRead(ctx context.Context, accountID, appID string, now time.Time, limit int) error {
	id, err := parseID(appID)
	if err != nil {
		return err
	}
	account, err := parseID(accountID)
	if err != nil {
		return err
	}
	hour := pgtype.Timestamptz{Time: now.UTC().Truncate(time.Hour), Valid: true}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.q.LockAccountReads(ctx, tx, accountID); err != nil {
			return fmt.Errorf("webagents: lock site reads: %w", err)
		}
		used, err := s.q.AccountReads(ctx, tx, sqlc.AccountReadsParams{AccountID: account, Hour: hour})
		if err != nil {
			return fmt.Errorf("webagents: count site reads: %w", err)
		}
		if int(used) >= limit {
			return ErrTooManyReads
		}
		if err := s.q.TakeRead(ctx, tx, sqlc.TakeReadParams{AppID: id, Hour: hour}); err != nil {
			return fmt.Errorf("webagents: take site read: %w", err)
		}
		return nil
	})
}

// Seen records that the running agent has the settings of revision.
func (s *Store) Seen(ctx context.Context, appID string, revision int64) error {
	id, err := parseID(appID)
	if err != nil {
		return err
	}
	if err := s.q.Seen(ctx, s.pool, sqlc.SeenParams{AppID: id, SeenRevision: pgtype.Int8{Int64: revision, Valid: true}}); err != nil {
		return fmt.Errorf("webagents: seen: %w", err)
	}
	return nil
}

// SetServices replaces the agent's services by what change makes of them, one
// change at a time.
func (s *Store) SetServices(ctx context.Context, appID string, change func([]api.WebAgentService) ([]api.WebAgentService, error)) error {
	id, err := parseID(appID)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		raw, err := s.q.LockServices(ctx, tx, id)
		if err != nil {
			return fmt.Errorf("webagents: lock services: %w", notFound(err))
		}
		var services []api.WebAgentService
		if err := json.Unmarshal(raw, &services); err != nil {
			return fmt.Errorf("webagents: read services: %w", err)
		}
		if services, err = change(services); err != nil {
			return err
		}
		if services == nil {
			services = []api.WebAgentService{}
		}
		if raw, err = json.Marshal(services); err != nil {
			return err
		}
		if err := s.q.SetServices(ctx, tx, sqlc.SetServicesParams{AppID: id, Services: raw}); err != nil {
			return fmt.Errorf("webagents: set services: %w", err)
		}
		return nil
	})
}
