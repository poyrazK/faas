package api

import (
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/cursor"
)

// MaxDeploymentSnapshotBytes bounds the opaque snapshot echoed on each request.
const MaxDeploymentSnapshotBytes = 4096

// DeploymentCursor encodes the exact store timestamp, which can have finer
// precision than the display timestamp on a deployment.
func DeploymentCursor(at time.Time, id string) string {
	return "d1." + cursor.Encode(cursor.Key{CreatedAt: at.UTC(), ID: id})
}

var errDeploymentCursor = errors.New("invalid deployment history cursor")

// ParseDeploymentCursor also accepts the original exclusive timestamp cutoff.
// A missing ID means that all rows at that timestamp are excluded.
func ParseDeploymentCursor(raw string) (cursor.Key, error) {
	if raw == "" {
		return cursor.Key{}, nil
	}
	if len(raw) > 256 {
		return cursor.Key{}, errDeploymentCursor
	}
	encoded, tuple := strings.CutPrefix(raw, "d1.")
	if !tuple {
		at, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil || at.IsZero() {
			return cursor.Key{}, errDeploymentCursor
		}
		return cursor.Key{CreatedAt: at}, nil
	}
	k, err := cursor.Decode(encoded)
	if err != nil || k.IsZero() || DeploymentCursor(k.CreatedAt, k.ID) != raw {
		return cursor.Key{}, errDeploymentCursor
	}
	// PgStore uses UUIDs and MemStore uses their 32-digit hexadecimal form.
	id, err := uuid.Parse(k.ID)
	if err != nil || (id.String() != k.ID && strings.ReplaceAll(id.String(), "-", "") != k.ID) {
		return cursor.Key{}, errDeploymentCursor
	}
	return k, nil
}

// Continuation prefers the keyset cursor. Never silently fall back to a
// timestamp in the middle of a keyset walk or accept a non-advancing page.
func (p DeploymentListResponse) Continuation(before string) (string, error) {
	if p.NextCursor == "" {
		if p.NextBefore == "" {
			return "", nil
		}
		if strings.HasPrefix(before, "d1.") || p.NextBefore == before || strings.HasPrefix(p.NextBefore, "d1.") {
			return "", errDeploymentCursor
		}
		// Legacy timestamps must decrease even when the UTC offset or
		// fractional precision changes. Other legacy tokens are opaque.
		if prev, err := time.Parse(time.RFC3339Nano, before); err == nil {
			if next, err := time.Parse(time.RFC3339Nano, p.NextBefore); err == nil && !next.Before(prev) {
				return "", errDeploymentCursor
			}
		}
		return p.NextBefore, nil
	}
	next, err := ParseDeploymentCursor(p.NextCursor)
	if err != nil || next.ID == "" || len(p.Items) == 0 || p.Items[len(p.Items)-1].ID != next.ID || p.NextBefore != next.CreatedAt.UTC().Format(time.RFC3339Nano) {
		return "", errDeploymentCursor
	}
	if before != "" {
		prev, err := ParseDeploymentCursor(before)
		if err != nil || next.CreatedAt.After(prev.CreatedAt) || (next.CreatedAt.Equal(prev.CreatedAt) && next.ID >= prev.ID) {
			return "", errDeploymentCursor
		}
	}
	return p.NextCursor, nil
}
