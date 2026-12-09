package state

import (
	"context"
	"fmt"
	"slices"
)

type PRPreviewMemberReader interface {
	PRPreviewRootForMember(ctx context.Context, accountID, memberID string, prNumber int) (string, error)
}

// PRPreviewRootForMember resolves a member only when it belongs to one open
// PR preview root within its resource account.
func (s *PgStore) PRPreviewRootForMember(ctx context.Context, accountID, memberID string, prNumber int) (string, error) {
	rows, err := s.pool.Query(ctx, `
		select distinct root_app_id::text from pr_preview_sets
		where account_id = $1::uuid and pr_number = $2 and closed_at is null
		  and member_app_ids @> array[$3::text]
		limit 2`, accountID, prNumber, memberID)
	if err != nil {
		return "", fmt.Errorf("read PR preview root: %w", err)
	}
	defer rows.Close()
	var root string
	for rows.Next() {
		if root != "" {
			return "", ErrConflict
		}
		if err := rows.Scan(&root); err != nil {
			return "", err
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if root == "" {
		return "", ErrNotFound
	}
	return root, nil
}

func (m *MemStore) PRPreviewRootForMember(_ context.Context, accountID, memberID string, prNumber int) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var root string
	for _, set := range m.previewSets {
		if set.Closed || set.PRNumber != prNumber || m.apps[set.RootAppID].AccountID != accountID ||
			!slices.Contains(set.MemberAppIDs, memberID) {
			continue
		}
		if root != "" && root != set.RootAppID {
			return "", ErrConflict
		}
		root = set.RootAppID
	}
	if root == "" {
		return "", ErrNotFound
	}
	return root, nil
}
