package state

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// AnalyticsSubjectLink says an anonymous identifier is a user
// (ADR-20261220100138 §1). Both are analytics subject hashes
// (AnalyticsSubjectHash). Source is who sent it: AnalyticsSourceApp,
// AnalyticsSourceServer or AnalyticsSourceBrowser.
type AnalyticsSubjectLink struct {
	AnonymousHash []byte
	SubjectHash   []byte
	Source        string
	At            time.Time
}

// AnalyticsLinkResult counts a batch of links by outcome.
type AnalyticsLinkResult struct {
	// Linked made or re-pointed a link; Unchanged already held.
	Linked, Unchanged int
	// Conflict broke the first-link or one-level rule; Limit would give the
	// user more than its maximum of anonymous identifiers.
	Conflict, Limit int
	// Accepted says, per link in order, whether it holds after the batch
	// (Linked or Unchanged).
	Accepted []bool
}

// AnalyticsIdentityStore records identity links.
type AnalyticsIdentityStore interface {
	// LinkAnalyticsSubjects applies links in order. An anonymous hash links
	// to one user: a browser link never re-points it, an app or server link
	// does. A user is never itself an anonymous identifier of another, an
	// anonymous identifier never has links of its own, and a user has at
	// most maxPerSubject anonymous identifiers.
	LinkAnalyticsSubjects(ctx context.Context, environmentID string, links []AnalyticsSubjectLink, maxPerSubject int) (AnalyticsLinkResult, error)
}

// linkOutcome decides one link from the state it touches.
type linkOutcome int

const (
	linkApply linkOutcome = iota
	linkUnchanged
	linkConflict
	linkLimit
)

// decideAnalyticsLink applies ADR-20261220100138 §1's rules. existing is the
// anonymous hash's current user (nil when unlinked); subjectIsAnonymous says
// the user is itself linked as an anonymous identifier; anonymousIsUser says
// the anonymous hash is already a user (anonymous identifiers link to it or
// it has a profile); subjectLinks is how many link to the user.
func decideAnalyticsLink(l AnalyticsSubjectLink, existing []byte, subjectIsAnonymous, anonymousIsUser bool, subjectLinks int64, maxPerSubject int) linkOutcome {
	switch {
	case bytes.Equal(l.AnonymousHash, l.SubjectHash):
		return linkUnchanged
	case existing != nil && bytes.Equal(existing, l.SubjectHash):
		return linkUnchanged
	case subjectIsAnonymous || anonymousIsUser:
		return linkConflict
	case existing != nil && l.Source == AnalyticsSourceBrowser:
		return linkConflict
	case subjectLinks >= int64(maxPerSubject):
		return linkLimit
	}
	return linkApply
}

func (r *AnalyticsLinkResult) add(o linkOutcome) {
	r.Accepted = append(r.Accepted, o == linkApply || o == linkUnchanged)
	switch o {
	case linkApply:
		r.Linked++
	case linkUnchanged:
		r.Unchanged++
	case linkConflict:
		r.Conflict++
	case linkLimit:
		r.Limit++
	}
}

func validAnalyticsLink(l AnalyticsSubjectLink) error {
	if len(l.AnonymousHash) != 32 || len(l.SubjectHash) != 32 {
		return errors.New("analytics link: hashes are 32 bytes")
	}
	switch l.Source {
	case AnalyticsSourceApp, AnalyticsSourceServer, AnalyticsSourceBrowser:
		return nil
	}
	return fmt.Errorf("analytics link: unknown source %q", l.Source)
}

// LinkAnalyticsSubjects implements AnalyticsIdentityStore.
func (s *PgStore) LinkAnalyticsSubjects(ctx context.Context, environmentID string, links []AnalyticsSubjectLink, maxPerSubject int) (AnalyticsLinkResult, error) {
	var res AnalyticsLinkResult
	if len(links) == 0 {
		return res, nil
	}
	for _, l := range links {
		if err := validAnalyticsLink(l); err != nil {
			return res, err
		}
	}
	env := uuidToPgtype(environmentID)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		res = AnalyticsLinkResult{}
		q := sqlc.New()
		if err := q.LockAnalyticsSubjectLinks(ctx, tx, env); err != nil {
			return err
		}
		for _, l := range links {
			var existing []byte
			cur, err := q.GetAnalyticsSubjectLink(ctx, tx, sqlc.GetAnalyticsSubjectLinkParams{EnvironmentID: env, AnonymousHash: l.AnonymousHash})
			switch {
			case err == nil:
				existing = cur.SubjectHash
			case !errors.Is(err, pgx.ErrNoRows):
				return err
			}
			subj, err := q.AnalyticsSubjectLinkRoles(ctx, tx, sqlc.AnalyticsSubjectLinkRolesParams{EnvironmentID: env, Hash: l.SubjectHash})
			if err != nil {
				return err
			}
			anon, err := q.AnalyticsSubjectLinkRoles(ctx, tx, sqlc.AnalyticsSubjectLinkRolesParams{EnvironmentID: env, Hash: l.AnonymousHash})
			if err != nil {
				return err
			}
			o := decideAnalyticsLink(l, existing, subj.IsAnonymous, anon.Linked > 0 || anon.HasProfile, subj.Linked, maxPerSubject)
			res.add(o)
			if o != linkApply {
				continue
			}
			if err := q.UpsertAnalyticsSubjectLink(ctx, tx, sqlc.UpsertAnalyticsSubjectLinkParams{EnvironmentID: env,
				AnonymousHash: l.AnonymousHash, SubjectHash: l.SubjectHash, Source: l.Source, LinkedAt: pgTimestamptzUTC(l.At)}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return AnalyticsLinkResult{}, fmt.Errorf("link analytics subjects: %w", err)
	}
	return res, nil
}

type memSubjectLink struct {
	subjectHash []byte
	source      string
	at          time.Time
}

// LinkAnalyticsSubjects implements AnalyticsIdentityStore.
func (m *MemStore) LinkAnalyticsSubjects(_ context.Context, environmentID string, links []AnalyticsSubjectLink, maxPerSubject int) (AnalyticsLinkResult, error) {
	var res AnalyticsLinkResult
	for _, l := range links {
		if err := validAnalyticsLink(l); err != nil {
			return AnalyticsLinkResult{}, err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	fe := m.flagEventsLocked()
	if fe.subjectLinks == nil {
		fe.subjectLinks = map[string]map[string]memSubjectLink{}
	}
	env := fe.subjectLinks[environmentID]
	if env == nil {
		env = map[string]memSubjectLink{}
		fe.subjectLinks[environmentID] = env
	}
	linkedTo := func(h []byte) int64 {
		var n int64
		for _, l := range env {
			if bytes.Equal(l.subjectHash, h) {
				n++
			}
		}
		return n
	}
	for _, l := range links {
		var existing []byte
		if cur, ok := env[hex.EncodeToString(l.AnonymousHash)]; ok {
			existing = cur.subjectHash
		}
		_, subjectIsAnonymous := env[hex.EncodeToString(l.SubjectHash)]
		_, anonymousHasProfile := fe.subjectProfiles[environmentID][hex.EncodeToString(l.AnonymousHash)]
		o := decideAnalyticsLink(l, existing, subjectIsAnonymous, linkedTo(l.AnonymousHash) > 0 || anonymousHasProfile, linkedTo(l.SubjectHash), maxPerSubject)
		res.add(o)
		if o == linkApply {
			env[hex.EncodeToString(l.AnonymousHash)] = memSubjectLink{subjectHash: bytes.Clone(l.SubjectHash), source: l.Source, at: l.At.UTC()}
		}
	}
	return res, nil
}

// resolvedSubjectLocked is the user an anonymous subject hash links to, or
// the hash itself.
func (m *MemStore) resolvedSubjectLocked(environmentID string, hash []byte) []byte {
	if l, ok := m.flagEventsLocked().subjectLinks[environmentID][hex.EncodeToString(hash)]; ok {
		return l.subjectHash
	}
	return hash
}
