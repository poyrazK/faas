package managedpostgres

import (
	"context"
	"sort"
	"time"
)

var _ LocalLoginStore = (*MemoryStore)(nil)

func localLoginLive(login LocalLogin, now time.Time) bool {
	return login.State != LocalLoginRevoked && login.ExpiresAt.After(now)
}

func (s *MemoryStore) InsertLocalLogin(_ context.Context, login LocalLogin, maxLive int) (int, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.localLogins == nil {
		s.localLogins = map[string]LocalLogin{}
	}
	if _, exists := s.localLogins[login.ID]; exists {
		return 0, false, ErrConflict
	}
	live := 0
	for _, existing := range s.localLogins {
		if existing.AccountID == login.AccountID && existing.AppID == login.AppID && localLoginLive(existing, login.CreatedAt) {
			live++
		}
	}
	if live >= maxLive {
		return live, false, nil
	}
	s.localLogins[login.ID] = login
	return live, true, nil
}

func (s *MemoryStore) ExtendAppLocalLogins(_ context.Context, accountID, appID string, leaseEnd, now time.Time, maxTTL time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, login := range s.localLogins {
		if login.AccountID != accountID || login.AppID != appID || !login.ExpiresAt.After(now) ||
			(login.State != LocalLoginIssuing && login.State != LocalLoginOpen) {
			continue
		}
		expires := login.CreatedAt.Add(maxTTL)
		if leaseEnd.Before(expires) {
			expires = leaseEnd
		}
		if expires.After(login.CreatedAt) {
			login.ExpiresAt = expires
			s.localLogins[id] = login
		}
	}
	return nil
}

func (s *MemoryStore) OpenLocalLogin(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	login, ok := s.localLogins[id]
	if !ok {
		return ErrNotFound
	}
	if login.State != LocalLoginIssuing {
		return ErrConflict
	}
	login.State = LocalLoginOpen
	s.localLogins[id] = login
	return nil
}

func (s *MemoryStore) GetLocalLogin(_ context.Context, accountID, id string) (LocalLogin, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	login, ok := s.localLogins[id]
	if !ok || login.AccountID != accountID {
		return LocalLogin{}, ErrNotFound
	}
	return login, nil
}

func (s *MemoryStore) RequestLocalLoginRevoke(_ context.Context, accountID, id string, now time.Time) (LocalLogin, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	login, ok := s.localLogins[id]
	if !ok || login.AccountID != accountID {
		return LocalLogin{}, ErrNotFound
	}
	if login.State != LocalLoginRevoked {
		login.State, login.RetryAt = LocalLoginRevoking, now
		s.localLogins[id] = login
	}
	return login, nil
}

func (s *MemoryStore) RequestAppLocalLoginRevokes(_ context.Context, accountID, appID string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, login := range s.localLogins {
		if login.AccountID == accountID && login.AppID == appID && login.State != LocalLoginRevoked {
			login.State, login.RetryAt = LocalLoginRevoking, now
			s.localLogins[id] = login
		}
	}
	return nil
}

func (s *MemoryStore) MarkLocalLoginRevoked(_ context.Context, id string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	login, ok := s.localLogins[id]
	if !ok {
		return ErrNotFound
	}
	login.State, login.RevokedAt = LocalLoginRevoked, now
	s.localLogins[id] = login
	return nil
}

func (s *MemoryStore) DueLocalLogins(_ context.Context, now, issuingBefore time.Time, limit int) ([]LocalLogin, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var due []LocalLogin
	for _, login := range s.localLogins {
		if login.RetryAt.After(now) {
			continue
		}
		switch {
		case login.State == LocalLoginRevoking,
			login.State == LocalLoginOpen && !login.ExpiresAt.After(now),
			login.State == LocalLoginIssuing && !login.CreatedAt.After(issuingBefore):
			due = append(due, login)
		}
	}
	sort.Slice(due, func(i, j int) bool {
		if !due[i].RetryAt.Equal(due[j].RetryAt) {
			return due[i].RetryAt.Before(due[j].RetryAt)
		}
		return due[i].ID < due[j].ID
	})
	if limit > 0 && len(due) > limit {
		due = due[:limit]
	}
	return due, nil
}

func (s *MemoryStore) RetryLocalLogin(_ context.Context, id string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	login, ok := s.localLogins[id]
	if !ok {
		return ErrNotFound
	}
	login.RetryAt = at
	s.localLogins[id] = login
	return nil
}
