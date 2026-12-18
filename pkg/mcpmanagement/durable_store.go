package mcpmanagement

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gofrs/flock"

	"github.com/onebox-faas/faas/pkg/secretbox"
)

const stateFormat = "gregale-mcp-state-v1"
const maxStateBytes = 32 << 20

// StateStore is an encrypted, single-writer bridge journal. Its key must be
// provided independently of the stored state and retained across restarts.
// A self-hosted bridge keeps it in a private file; the hosted bridge keeps it
// in Postgres under a lease (ADR-20261026195952).
type StateStore struct {
	mu      sync.Mutex
	persist statePersistence
	records map[string]json.RawMessage
	failure error
	closed  bool
	// seqs is the snapshot sequence of each record set through
	// updateSnapshot, so an older snapshot committed late never replaces a
	// newer one.
	seqs map[string]uint64
}

// statePersistence makes the store's records durable.
type statePersistence interface {
	load() (map[string]json.RawMessage, error)
	// commit makes records durable. changed names the namespaces this update
	// set or removed; a backend that stores the records whole may ignore it.
	commit(records map[string]json.RawMessage, changed []string) error
	close() error
}

func openStateStore(persist statePersistence) (*StateStore, error) {
	records, err := persist.load()
	if err != nil {
		_ = persist.close()
		return nil, err
	}
	if records == nil {
		records = map[string]json.RawMessage{}
	}
	return &StateStore{persist: persist, records: records}, nil
}

// OpenStateStore locks a private state directory until Close. The key file must
// contain 32 random raw bytes or 64 hex characters and have private permissions.
// Endpoint/grant bindings are checked when the HTTP handler restores the store.
func OpenStateStore(path, keyPath string) (*StateStore, error) {
	if path == "" || keyPath == "" {
		return nil, errors.New("state file and independent key file are both required")
	}
	aead, err := readStateKey(keyPath)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("create MCP state directory: %w", err)
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("MCP state directory must be a private directory (0700)")
	}
	lockPath := path + ".lock"
	if info, err := os.Lstat(lockPath); err == nil && (!info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0) {
		return nil, errors.New("MCP state lock must be a private regular file")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	lock := flock.New(lockPath, flock.SetPermissions(0600))
	acquired, err := lock.TryLock()
	if err != nil || !acquired {
		_ = lock.Close()
		return nil, errors.New("MCP state is already in use or cannot be locked")
	}
	return openStateStore(&fileState{path: path, lock: lock, aead: aead})
}

// readStateKey reads the independent 32-byte state key. The key is an
// operator-provisioned secret, so it takes the platform's secret-file modes:
// the hosted bridge receives it through systemd LoadCredential=, which exposes
// it as a 0440 root-owned file the unit's user reads through an ACL
// (production rc.300, 2026-10-28: a 0600-only check kept the bridge from starting).
func readStateKey(keyPath string) (cipher.AEAD, error) {
	key, err := readPrivateFile(keyPath, 128, secretbox.AllowedSecretFileMode)
	if err != nil {
		return nil, fmt.Errorf("read MCP state key: %w", err)
	}
	if len(key) != 32 {
		key, err = hex.DecodeString(strings.TrimSpace(string(key)))
	}
	if err != nil || len(key) != 32 {
		return nil, errors.New("MCP state key must be 32 raw bytes or 64 hex characters")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// ownerOnly is the mode rule for the files the bridge writes itself.
func ownerOnly(perm os.FileMode) bool { return perm&0077 == 0 }

func readPrivateFile(path string, limit int64, allowed func(os.FileMode) bool) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !allowed(info.Mode().Perm()) {
		return nil, fmt.Errorf("must be a private regular file, not %s", info.Mode())
	}
	f, err := os.Open(path) //nolint:forbidigo // operator-owned state/key path, checked above for private permissions and no symlink
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(data)) > limit {
		return nil, errors.New("private file is too large")
	}
	return data, err
}

func (s *StateStore) read(namespace string, value any) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failure != nil || s.closed {
		return errors.New("MCP state unavailable")
	}
	if data := s.records[namespace]; len(data) > 0 {
		return json.Unmarshal(data, value)
	}
	return nil
}

func (s *StateStore) update(namespace string, value any) error {
	return s.updateSnapshot(namespace, value, 0)
}

// updateMany commits related history, lookup and replay records atomically.
func (s *StateStore) updateMany(values map[string]any) error {
	return s.updateManySnapshot(values, nil)
}

// updateSnapshot preserves the ordering of snapshots taken under the caller's
// lock and committed outside it. Unchanged bytes need no durable write.
func (s *StateStore) updateSnapshot(namespace string, value any, seq uint64) error {
	return s.updateManySnapshot(map[string]any{namespace: value}, map[string]uint64{namespace: seq})
}

func (s *StateStore) updateManySnapshot(values map[string]any, sequences map[string]uint64) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failure != nil || s.closed {
		return errors.New("MCP state unavailable; restart after restoring storage")
	}
	encoded := make(map[string]json.RawMessage, len(values))
	for namespace, value := range values {
		data, err := json.Marshal(value)
		if err != nil {
			return err
		}
		encoded[namespace] = data
	}
	if s.seqs == nil {
		s.seqs = map[string]uint64{}
	}
	var changed []string
	for namespace, value := range values {
		seq := sequences[namespace]
		if seq != 0 && seq < s.seqs[namespace] {
			continue
		}
		if seq != 0 {
			s.seqs[namespace] = seq
		}
		if value == nil {
			if _, ok := s.records[namespace]; ok {
				delete(s.records, namespace)
				changed = append(changed, namespace)
			}
		} else if !bytes.Equal(s.records[namespace], encoded[namespace]) {
			s.records[namespace] = encoded[namespace]
			changed = append(changed, namespace)
		}
	}
	if snapshot, ok := values["oauth"].(oauthSnapshot); ok && (sequences["oauth"] == 0 || sequences["oauth"] >= s.seqs["oauth"]) {
		now := time.Now()
		for key := range s.records {
			for _, prefix := range []string{"plans/", "environment-plans/", memoryPlansNamespace, "actions/", workloadActionsNamespace, environmentActionsNamespace, budgetActionsNamespace, budgetOutcomeNamespace, deploymentOutcomeNamespace, promotionOutcomeNamespace, rollbackOutcomeNamespace, serviceRollbackOutcomeNamespace, serviceAbortOutcomeNamespace, namedServiceAbortOutcomeNamespace, environmentRollbackOutcomeNamespace, environmentPromotionOutcomeNamespace, scalingActionsNamespace, configActionsNamespace, configRollbackActionsNamespace, cronActionsNamespace, scalingOutcomeNamespace, configOutcomeNamespace, configRollbackOutcomeNamespace, deploymentCursorKeyNamespace} {
				if grantID, matched := strings.CutPrefix(key, prefix); matched {
					if strings.HasPrefix(grantID, "agent-key/") && retainedAgentState(s.records, grantID, now) {
						break
					}
					if _, active := snapshot.Grants[grantID]; !active {
						delete(s.records, key)
						changed = append(changed, key)
					}
					break
				}
			}
		}
	}
	if len(changed) == 0 {
		return nil
	}
	// Memory is ahead of storage after a failed commit. Disable the bridge so
	// neither a replay nor a receipt can use an uncommitted snapshot.
	if err := s.persist.commit(s.records, changed); err != nil {
		s.failure = err
		return errors.New("MCP state could not be committed; further access disabled")
	}
	return nil
}

// Headless connections retain read-only recovery for the same bounded history
// lifetime as OAuth grants, even after their replay plans expire.
func retainedAgentState(records map[string]json.RawMessage, grantID string, now time.Time) bool {
	if liveAgentPlans(records["plans/"+grantID], now) || liveAgentPlans(records["environment-plans/"+grantID], now) || liveMemoryPlans(records[memoryPlansNamespace+grantID], now) {
		return true
	}
	for _, prefix := range []string{"actions/", workloadActionsNamespace, environmentActionsNamespace, budgetActionsNamespace, scalingActionsNamespace, configActionsNamespace, configRollbackActionsNamespace, cronActionsNamespace} {
		var saved struct {
			Items map[string]struct {
				RetainedUntil time.Time `json:"retained_until"`
			}
		}
		if json.Unmarshal(records[prefix+grantID], &saved) != nil {
			continue
		}
		for _, entry := range saved.Items {
			if now.Before(entry.RetainedUntil) {
				return true
			}
		}
	}
	return false
}

// fail disables further access, as a failed commit does.
func (s *StateStore) fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failure == nil {
		s.failure = err
	}
}

// Headless receipts are not OAuth grants; expire their namespace only once
// every plan has expired, without retaining the key or its bearer token.
func liveAgentPlans(data json.RawMessage, now time.Time) bool {
	var plans map[string]struct {
		Plan struct {
			ExpiresAt time.Time `json:"expires_at"`
		}
	}
	if json.Unmarshal(data, &plans) != nil {
		return false
	}
	for _, p := range plans {
		if p.Plan.ExpiresAt.After(now) {
			return true
		}
	}
	return false
}

func (s *StateStore) available() bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failure == nil && !s.closed
}

// Close releases the single-writer lease; it never deletes committed state.
func (s *StateStore) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	// Closing waits for the Postgres lease renewal to stop, and a renewal
	// that just lost the lease records that through fail, under s.mu: hold
	// it here and both wait forever. Marking the store closed first keeps
	// every read and write out meanwhile.
	return s.persist.close()
}

// fileState seals every record into one private file, replaced atomically.
type fileState struct {
	path string
	lock *flock.Flock
	aead cipher.AEAD
}

func (f *fileState) load() (map[string]json.RawMessage, error) {
	data, err := readPrivateFile(f.path, maxStateBytes, ownerOnly)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read MCP state: %w", err)
	}
	n := f.aead.NonceSize()
	if len(data) < n {
		return nil, errors.New("invalid encrypted MCP state")
	}
	plain, err := f.aead.Open(nil, data[:n], data[n:], []byte(stateFormat))
	if err != nil {
		return nil, errors.New("MCP state authentication failed; use the original key and unmodified state")
	}
	var records map[string]json.RawMessage
	if err := json.Unmarshal(plain, &records); err != nil || records == nil {
		return nil, errors.New("invalid MCP state records")
	}
	return records, nil
}

func (f *fileState) commit(records map[string]json.RawMessage, _ []string) error {
	plain, err := json.Marshal(records)
	if err != nil {
		return err
	}
	nonce := make([]byte, f.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	data := f.aead.Seal(nonce, nonce, plain, []byte(stateFormat))
	if len(data) > maxStateBytes {
		return errors.New("MCP state capacity reached")
	}
	temp, err := os.CreateTemp(filepath.Dir(f.path), ".mcp-state-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temp.Name()) }()
	if _, err = temp.Write(data); err == nil {
		err = temp.Sync()
	}
	closeErr := temp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(temp.Name(), f.path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(f.path)) //nolint:forbidigo // private operator-owned directory validated during OpenStateStore; opened only for fsync
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.Sync()
}

func (f *fileState) close() error {
	return f.lock.Unlock()
}
