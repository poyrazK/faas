package state

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// AnalyticsProfileUpdate changes one user's profile (ADR-20261220100138
// §4): Set keys take their values, Unset keys are removed, the rest are
// kept. SubjectHash may be an anonymous identifier; the update then goes to
// the user it links to. Create lets the update make a profile for a subject
// that has none and no link: an identify and an app or server update do, a
// browser update does not, because Gregale cannot tell a browser's
// anonymous identifier from a user.
type AnalyticsProfileUpdate struct {
	SubjectHash []byte
	Set         map[string]string
	Unset       []string
	Create      bool
	At          time.Time
}

// AnalyticsProfileLimits bounds profiles: MaxProfiles per environment,
// MaxProperties per profile and MaxKeys distinct keys per environment.
type AnalyticsProfileLimits struct {
	MaxProfiles   int64
	MaxProperties int
	MaxKeys       int
}

// AnalyticsProfileResult counts a batch of profile updates by outcome.
type AnalyticsProfileResult struct {
	// Updated wrote a profile. Unknown named a subject without a profile or
	// a link and could not create one. Limit would have created a profile
	// over MaxProfiles.
	Updated, Unknown, Limit int
	// DroppedKeys counts set keys left out by MaxProperties or MaxKeys.
	DroppedKeys int
}

// AnalyticsProfile is a user's stored profile.
type AnalyticsProfile struct {
	Properties          map[string]string
	FirstSeen, LastSeen time.Time
}

// AnalyticsProfileStore keeps user profiles.
type AnalyticsProfileStore interface {
	// ApplyAnalyticsProfiles applies updates in order.
	ApplyAnalyticsProfiles(ctx context.Context, environmentID string, updates []AnalyticsProfileUpdate, limits AnalyticsProfileLimits) (AnalyticsProfileResult, error)
	// GetAnalyticsProfile returns the profile of the user subjectHash is or
	// links to, or ErrNotFound.
	GetAnalyticsProfile(ctx context.Context, environmentID string, subjectHash []byte) (AnalyticsProfile, error)
}

func validAnalyticsProfileUpdate(u AnalyticsProfileUpdate) error {
	if len(u.SubjectHash) != 32 {
		return errors.New("analytics profile: subject hash is 32 bytes")
	}
	return nil
}

// mergeAnalyticsProfile applies u to cur and returns the new properties and
// how many set keys were dropped. known says which of u's set keys the
// environment has registered; an unregistered key is over MaxKeys. Keys are
// taken in sorted order so the outcome does not depend on map order.
func mergeAnalyticsProfile(cur map[string]string, u AnalyticsProfileUpdate, known map[string]bool, maxProperties int) (map[string]string, int) {
	out := maps.Clone(cur)
	if out == nil {
		out = map[string]string{}
	}
	for _, k := range u.Unset {
		delete(out, k)
	}
	dropped := 0
	for _, k := range slices.Sorted(maps.Keys(u.Set)) {
		_, has := out[k]
		if !known[k] || (!has && len(out) >= maxProperties) {
			dropped++
			continue
		}
		out[k] = u.Set[k]
	}
	return out, dropped
}

// ApplyAnalyticsProfiles implements AnalyticsProfileStore.
func (s *PgStore) ApplyAnalyticsProfiles(ctx context.Context, environmentID string, updates []AnalyticsProfileUpdate, limits AnalyticsProfileLimits) (AnalyticsProfileResult, error) {
	var res AnalyticsProfileResult
	if len(updates) == 0 {
		return res, nil
	}
	for _, u := range updates {
		if err := validAnalyticsProfileUpdate(u); err != nil {
			return res, err
		}
	}
	env := uuidToPgtype(environmentID)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		res = AnalyticsProfileResult{}
		q := sqlc.New()
		// The links lock also serialises the profile count and key caps.
		if err := q.LockAnalyticsSubjectLinks(ctx, tx, env); err != nil {
			return err
		}
		count, err := q.CountAnalyticsSubjectProfiles(ctx, tx, env)
		if err != nil {
			return err
		}
		for _, u := range updates {
			created, err := applyAnalyticsProfilePg(ctx, q, tx, environmentID, u, limits, count, &res)
			if err != nil {
				return err
			}
			if created {
				count++
			}
		}
		return nil
	})
	if err != nil {
		return AnalyticsProfileResult{}, fmt.Errorf("apply analytics profiles: %w", err)
	}
	return res, nil
}

func applyAnalyticsProfilePg(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, environmentID string, u AnalyticsProfileUpdate, limits AnalyticsProfileLimits, count int64, res *AnalyticsProfileResult) (created bool, err error) {
	env := uuidToPgtype(environmentID)
	hash, linked := u.SubjectHash, false
	link, err := q.GetAnalyticsSubjectLink(ctx, tx, sqlc.GetAnalyticsSubjectLinkParams{EnvironmentID: env, AnonymousHash: hash})
	switch {
	case err == nil:
		hash, linked = link.SubjectHash, true
	case !errors.Is(err, pgx.ErrNoRows):
		return false, err
	}
	var cur map[string]string
	row, err := q.GetAnalyticsSubjectProfile(ctx, tx, sqlc.GetAnalyticsSubjectProfileParams{EnvironmentID: env, SubjectHash: hash})
	exists := err == nil
	switch {
	case exists:
		if err := json.Unmarshal(row.Properties, &cur); err != nil {
			return false, fmt.Errorf("stored profile: %w", err)
		}
	case !errors.Is(err, pgx.ErrNoRows):
		return false, err
	case !u.Create && !linked:
		res.Unknown++
		return false, nil
	case count >= limits.MaxProfiles:
		res.Limit++
		return false, nil
	}
	known := map[string]bool{}
	if len(u.Set) > 0 {
		keys := slices.Sorted(maps.Keys(u.Set))
		for _, k := range keys {
			if _, err := q.AddAnalyticsProfileKey(ctx, tx, sqlc.AddAnalyticsProfileKeyParams{EnvironmentID: env, Key: k, MaxKeys: int64(limits.MaxKeys)}); err != nil {
				return false, err
			}
		}
		rows, err := q.AnalyticsProfileKeysKnown(ctx, tx, sqlc.AnalyticsProfileKeysKnownParams{EnvironmentID: env, Keys: keys})
		if err != nil {
			return false, err
		}
		for _, k := range rows {
			known[k] = true
		}
	}
	props, dropped := mergeAnalyticsProfile(cur, u, known, limits.MaxProperties)
	res.DroppedKeys += dropped
	raw, err := json.Marshal(props)
	if err != nil {
		return false, err
	}
	if err := q.UpsertAnalyticsSubjectProfile(ctx, tx, sqlc.UpsertAnalyticsSubjectProfileParams{EnvironmentID: env,
		SubjectHash: hash, Properties: raw, SeenAt: pgTimestamptzUTC(u.At)}); err != nil {
		return false, err
	}
	res.Updated++
	return !exists, nil
}

// GetAnalyticsProfile implements AnalyticsProfileStore.
func (s *PgStore) GetAnalyticsProfile(ctx context.Context, environmentID string, subjectHash []byte) (AnalyticsProfile, error) {
	var out AnalyticsProfile
	env := uuidToPgtype(environmentID)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New()
		hash := subjectHash
		link, err := q.GetAnalyticsSubjectLink(ctx, tx, sqlc.GetAnalyticsSubjectLinkParams{EnvironmentID: env, AnonymousHash: hash})
		switch {
		case err == nil:
			hash = link.SubjectHash
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		row, err := q.GetAnalyticsSubjectProfile(ctx, tx, sqlc.GetAnalyticsSubjectProfileParams{EnvironmentID: env, SubjectHash: hash})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out = AnalyticsProfile{FirstSeen: row.FirstSeen.Time.UTC(), LastSeen: row.LastSeen.Time.UTC()}
		return json.Unmarshal(row.Properties, &out.Properties)
	})
	if err != nil {
		return AnalyticsProfile{}, fmt.Errorf("get analytics profile: %w", err)
	}
	return out, nil
}

type memSubjectProfile struct {
	properties          map[string]string
	firstSeen, lastSeen time.Time
}

// ApplyAnalyticsProfiles implements AnalyticsProfileStore.
func (m *MemStore) ApplyAnalyticsProfiles(_ context.Context, environmentID string, updates []AnalyticsProfileUpdate, limits AnalyticsProfileLimits) (AnalyticsProfileResult, error) {
	var res AnalyticsProfileResult
	for _, u := range updates {
		if err := validAnalyticsProfileUpdate(u); err != nil {
			return res, err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	fe := m.flagEventsLocked()
	if fe.subjectProfiles == nil {
		fe.subjectProfiles = map[string]map[string]*memSubjectProfile{}
		fe.profileKeys = map[string]map[string]bool{}
	}
	if fe.subjectProfiles[environmentID] == nil {
		fe.subjectProfiles[environmentID] = map[string]*memSubjectProfile{}
		fe.profileKeys[environmentID] = map[string]bool{}
	}
	profiles, keys := fe.subjectProfiles[environmentID], fe.profileKeys[environmentID]
	for _, u := range updates {
		hash := m.resolvedSubjectLocked(environmentID, u.SubjectHash)
		linked := !slices.Equal(hash, u.SubjectHash)
		id := hex.EncodeToString(hash)
		cur := profiles[id]
		switch {
		case cur != nil:
		case !u.Create && !linked:
			res.Unknown++
			continue
		case int64(len(profiles)) >= limits.MaxProfiles:
			res.Limit++
			continue
		default:
			cur = &memSubjectProfile{firstSeen: u.At.UTC(), lastSeen: u.At.UTC()}
			profiles[id] = cur
		}
		known := map[string]bool{}
		for _, k := range slices.Sorted(maps.Keys(u.Set)) {
			if !keys[k] && len(keys) < limits.MaxKeys {
				keys[k] = true
			}
			known[k] = keys[k]
		}
		props, dropped := mergeAnalyticsProfile(cur.properties, u, known, limits.MaxProperties)
		cur.properties = props
		if u.At.UTC().After(cur.lastSeen) {
			cur.lastSeen = u.At.UTC()
		}
		res.DroppedKeys += dropped
		res.Updated++
	}
	return res, nil
}

// GetAnalyticsProfile implements AnalyticsProfileStore.
func (m *MemStore) GetAnalyticsProfile(_ context.Context, environmentID string, subjectHash []byte) (AnalyticsProfile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.subjectProfileLocked(environmentID, subjectHash)
	if p == nil {
		return AnalyticsProfile{}, fmt.Errorf("get analytics profile: %w", ErrNotFound)
	}
	return AnalyticsProfile{Properties: maps.Clone(p.properties), FirstSeen: p.firstSeen, LastSeen: p.lastSeen}, nil
}

// subjectProfileLocked is the profile of the user hash is or links to.
func (m *MemStore) subjectProfileLocked(environmentID string, hash []byte) *memSubjectProfile {
	hash = m.resolvedSubjectLocked(environmentID, hash)
	return m.flagEventsLocked().subjectProfiles[environmentID][hex.EncodeToString(hash)]
}
