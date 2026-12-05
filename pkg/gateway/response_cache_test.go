// adr: 211
package gateway

import (
	"bytes"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

// responseCacheTestClock returns a controllable time source so
// tests can advance time deterministically. Each call returns a
// function that the caller reassigns via the returned setter.
func responseCacheTestClock(t *testing.T, start time.Time) (now func() time.Time, advance func(d time.Duration)) {
	t.Helper()
	mu := sync.Mutex{}
	current := start
	now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return current
	}
	advance = func(d time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		current = current.Add(d)
	}
	return now, advance
}

// responseCacheSampleKey returns a deterministic CacheKey
// distinct from any other sample by `i`. Used by table-driven
// tests so per-iteration keys don't collide.
func responseCacheSampleKey(i int) CacheKey {
	return CacheKey{
		AppID:          fmt.Sprintf("app-%d", i),
		DeploymentID:   fmt.Sprintf("dep-%d", i),
		RuleID:         fmt.Sprintf("rule-%d", i),
		Method:         "GET",
		NormalizedPath: fmt.Sprintf("/path/%d", i),
		VaryHash:       [32]byte{byte(i)},
	}
}

// TestResponseCache_NilReceiver_PassThrough pins the nil-cache
// pass-through. Every method on a nil *ResponseCache must be a
// no-op (or a no-op return) so the gateway code path can wire
// the cache through a pointer field that may legitimately be
// nil in unit tests / pre-wiring.
func TestResponseCache_NilReceiver_PassThrough(t *testing.T) {
	var c *ResponseCache
	if state, entry := c.Get(responseCacheSampleKey(0)); state != "" || entry != nil {
		t.Errorf("nil.Get: got (%q, %v), want (\"\", nil)", state, entry)
	}
	if ok := c.Put(responseCacheSampleKey(0), 200, nil, []byte("body"), time.Now(), time.Now(), nil); ok {
		t.Error("nil.Put returned true, want false")
	}
	c.InvalidateByApp("anything")
	c.InvalidateAll()
	if n := c.Len(); n != 0 {
		t.Errorf("nil.Len = %d, want 0", n)
	}
	if n := c.Bytes(); n != 0 {
		t.Errorf("nil.Bytes = %d, want 0", n)
	}
}

// TestResponseCache_PutThenGet_FreshHit pins the canonical
// happy-path: insert an entry, read it back, observe a fresh
// hit. The clock does not advance between Put and Get, so the
// fresh window is intact.
func TestResponseCache_PutThenGet_FreshHit(t *testing.T) {
	start := time.Date(2026, 8, 20, 10, 0, 0, 0, time.UTC)
	now, _ := responseCacheTestClock(t, start)
	c := NewResponseCacheWithClock(DefaultResponseCacheMaxBytes, now)
	k := responseCacheSampleKey(0)
	ruleAct := &state.EdgeRuleCacheAction{MaxAgeSeconds: 60, StaleIfErrorSeconds: 300}
	if !c.Put(k, 200, map[string][]string{"Content-Type": {"application/json"}}, []byte(`{"ok":true}`), start.Add(60*time.Second), start.Add(360*time.Second), ruleAct) {
		t.Fatal("Put returned false, want true")
	}
	state, entry := c.Get(k)
	if state != "fresh" {
		t.Errorf("Get state = %q, want fresh", state)
	}
	if entry == nil {
		t.Fatal("Get entry = nil, want non-nil")
	}
	if !bytes.Equal(entry.body, []byte(`{"ok":true}`)) {
		t.Errorf("body = %q, want %q", entry.body, `{"ok":true}`)
	}
	if c.Len() != 1 {
		t.Errorf("Len = %d, want 1", c.Len())
	}
	if c.Bytes() <= len(entry.body) {
		t.Errorf("Bytes = %d must include metadata as well as %d body bytes", c.Bytes(), len(entry.body))
	}
}

// TestResponseCache_GetPastFresh_StaleOnErrorEligible pins the
// state transition: at now == freshUntil, the entry is past
// fresh but inside stale_if_error. The applier checks the
// outcome under the wake-failure gate; on a normal miss the
// entry is NOT served (that's the security property).
func TestResponseCache_GetPastFresh_StaleOnErrorEligible(t *testing.T) {
	start := time.Date(2026, 8, 20, 10, 0, 0, 0, time.UTC)
	now, advance := responseCacheTestClock(t, start)
	c := NewResponseCacheWithClock(DefaultResponseCacheMaxBytes, now)
	k := responseCacheSampleKey(0)
	ruleAct := &state.EdgeRuleCacheAction{MaxAgeSeconds: 60, StaleIfErrorSeconds: 300}
	c.Put(k, 200, nil, []byte("body"), start.Add(60*time.Second), start.Add(360*time.Second), ruleAct)
	advance(61 * time.Second) // 1 second past fresh
	state, entry := c.Get(k)
	if state != "stale_if_error_eligible" {
		t.Errorf("Get state = %q, want stale_if_error_eligible", state)
	}
	if entry == nil {
		t.Fatal("Get entry = nil, want non-nil (stale-on-error-eligible entries must still be returned so the applier can decide under the wake-failure gate)")
	}
}

func TestResponseCache_GetPastFresh_StaleWhileRevalidateEligible(t *testing.T) {
	start := time.Date(2026, 9, 22, 10, 0, 0, 0, time.UTC)
	now, advance := responseCacheTestClock(t, start)
	c := NewResponseCacheWithClock(DefaultResponseCacheMaxBytes, now)
	k := responseCacheSampleKey(7)
	c.PutWithWindows(
		k,
		200,
		nil,
		[]byte("body"),
		start.Add(30*time.Second),
		start.Add(90*time.Second),
		start.Add(330*time.Second),
		&state.EdgeRuleCacheAction{MaxAgeSeconds: 30, StaleWhileRevalidateSeconds: 60, StaleIfErrorSeconds: 300},
	)
	advance(31 * time.Second)
	got, entry := c.Get(k)
	if got != "stale_while_revalidate_eligible" || entry == nil {
		t.Fatalf("Get = (%q, %v), want stale_while_revalidate_eligible entry", got, entry)
	}
}

type memorySharedResponseCache struct {
	entries map[string]*cacheEntry
	err     error
	readErr error
}

func (m *memorySharedResponseCache) Get(k CacheKey) (*cacheEntry, error) {
	return m.entries[k.String()], m.readErr
}
func (m *memorySharedResponseCache) Put(entry *cacheEntry) error {
	m.entries[entry.key.String()] = entry
	return nil
}
func (m *memorySharedResponseCache) InvalidateByApp(appID string) error {
	if m.err != nil {
		return m.err
	}
	for k, entry := range m.entries {
		if entry.key.AppID == appID {
			delete(m.entries, k)
		}
	}
	return nil
}
func (m *memorySharedResponseCache) InvalidateByAppPath(appID, pathGlob string) error {
	if m.err != nil {
		return m.err
	}
	for k, entry := range m.entries {
		matched, err := pathGlobMatch(pathGlob, entry.key.NormalizedPath)
		if err != nil {
			return err
		}
		if entry.key.AppID == appID && matched {
			delete(m.entries, k)
		}
	}
	return nil
}
func (m *memorySharedResponseCache) InvalidateByAppTag(appID, tag string) error {
	if m.err != nil {
		return m.err
	}
	for k, entry := range m.entries {
		if entry.key.AppID == appID && hasCacheTag(entry.tags, tag) {
			delete(m.entries, k)
		}
	}
	return nil
}
func (m *memorySharedResponseCache) InvalidateAll() error {
	if m.err != nil {
		return m.err
	}
	m.entries = map[string]*cacheEntry{}
	return nil
}

func TestResponseCache_StrictPurgeReportsSharedStoreFailure(t *testing.T) {
	wantErr := errors.New("shared cache unavailable")
	shared := &memorySharedResponseCache{entries: map[string]*cacheEntry{}, err: wantErr}
	c := NewResponseCacheWithClock(DefaultResponseCacheMaxBytes, time.Now).WithSharedStore(shared)
	key := responseCacheSampleKey(44)
	now := time.Now()
	if !c.Put(key, 200, nil, []byte("body"), now.Add(time.Minute), now.Add(time.Minute), nil) {
		t.Fatal("Put returned false")
	}

	if err := c.InvalidateByAppPath(key.AppID, ""); !errors.Is(err, wantErr) {
		t.Fatalf("app-wide strict path purge error = %v, want %v", err, wantErr)
	}
	if c.Len() != 0 {
		t.Fatalf("local cache entries after failed shared purge = %d, want 0", c.Len())
	}
	if _, ok := shared.entries[key.String()]; !ok {
		t.Fatal("test setup expected the failed shared purge to leave its entry")
	}
	if err := c.InvalidateAllStrict(); !errors.Is(err, wantErr) {
		t.Fatalf("strict full purge error = %v, want %v", err, wantErr)
	}
}
func (m *memorySharedResponseCache) Close() error { return nil }

func TestResponseCache_SharedStoreHydratesAnotherGateway(t *testing.T) {
	now := time.Date(2026, 9, 22, 10, 0, 0, 0, time.UTC)
	shared := &memorySharedResponseCache{entries: map[string]*cacheEntry{}}
	writer := NewResponseCacheWithClock(DefaultResponseCacheMaxBytes, func() time.Time { return now }).WithSharedStore(shared)
	reader := NewResponseCacheWithClock(DefaultResponseCacheMaxBytes, func() time.Time { return now }).WithSharedStore(shared)
	key := responseCacheSampleKey(8)
	if !writer.Put(key, 200, nil, []byte("shared"), now.Add(time.Minute), now.Add(2*time.Minute), nil) {
		t.Fatal("writer.Put returned false")
	}
	state, entry := reader.Get(key)
	if state != "fresh" || entry == nil || string(entry.body) != "shared" {
		t.Fatalf("reader.Get = (%q, %v), want fresh shared entry", state, entry)
	}
	if reader.Len() != 1 {
		t.Fatalf("reader L1 was not hydrated; Len = %d", reader.Len())
	}
}

// TestResponseCache_GetPastStale_Expired pins the final state
// transition: at now == staleUntil, the entry is past the
// stale-on-error window and must be dropped. The store's
// byte counter reclaims the headroom immediately.
func TestResponseCache_GetPastStale_Expired(t *testing.T) {
	start := time.Date(2026, 8, 20, 10, 0, 0, 0, time.UTC)
	now, advance := responseCacheTestClock(t, start)
	c := NewResponseCacheWithClock(DefaultResponseCacheMaxBytes, now)
	k := responseCacheSampleKey(0)
	ruleAct := &state.EdgeRuleCacheAction{MaxAgeSeconds: 60, StaleIfErrorSeconds: 300}
	c.Put(k, 200, nil, []byte("body"), start.Add(60*time.Second), start.Add(360*time.Second), ruleAct)
	advance(361 * time.Second) // 1 second past stale
	state, entry := c.Get(k)
	if state != "" || entry != nil {
		t.Errorf("Get past stale = (%q, %v), want (\"\", nil)", state, entry)
	}
	if c.Len() != 0 {
		t.Errorf("Len = %d, want 0 (expired entries must be dropped on Get)", c.Len())
	}
	if c.Bytes() != 0 {
		t.Errorf("Bytes = %d, want 0 (expired entries must reclaim their headroom immediately)", c.Bytes())
	}
}

// TestResponseCache_PutOverPerEntryCap_Rejected pins the
// per-entry byte cap. A Put with a body > 1 MiB is rejected
// (NOT truncated) so the applier can count
// outcome="store_skipped" against the gateway cache metric.
func TestResponseCache_PutOverPerEntryCap_Rejected(t *testing.T) {
	now := time.Now
	c := NewResponseCacheWithClock(DefaultResponseCacheMaxBytes, now)
	k := responseCacheSampleKey(0)
	huge := bytes.Repeat([]byte("x"), ResponseCachePerEntryMaxBytes+1)
	if c.Put(k, 200, nil, huge, time.Now().Add(time.Minute), time.Now().Add(2*time.Minute), nil) {
		t.Fatal("Put of a body larger than the per-entry cap returned true, want false")
	}
	if c.Len() != 0 {
		t.Errorf("Len = %d, want 0 (oversize Put must NOT land in the store)", c.Len())
	}
}

// TestResponseCache_PutBeyondMaxBytes_LRUEvicts pins the
// bounded-by-byte-ceiling property. The store evicts the
// least-recently-used entry to make room. The test installs
// three small entries then a fourth one larger than the
// remaining headroom; the oldest must be evicted.
func TestResponseCache_PutBeyondMaxBytes_LRUEvicts(t *testing.T) {
	c := NewResponseCacheWithClock(3*1024, time.Now)
	ruleAct := &state.EdgeRuleCacheAction{MaxAgeSeconds: 60}
	now := time.Now()
	// Two complete entries fit; adding a third must evict the oldest.
	c.Put(responseCacheSampleKey(1), 200, nil, bytes.Repeat([]byte("a"), 80), now.Add(time.Minute), now.Add(2*time.Minute), ruleAct)
	c.Put(responseCacheSampleKey(2), 200, nil, bytes.Repeat([]byte("b"), 80), now.Add(time.Minute), now.Add(2*time.Minute), ruleAct)
	c.Put(responseCacheSampleKey(3), 200, nil, bytes.Repeat([]byte("c"), 80), now.Add(time.Minute), now.Add(2*time.Minute), ruleAct)
	if c.Bytes() > 3*1024 {
		t.Fatalf("Bytes = %d, want ≤ 3072 (LRU eviction must keep the store under the ceiling)", c.Bytes())
	}
	if state, _ := c.Get(responseCacheSampleKey(1)); state != "" {
		t.Errorf("LRU entry should have been evicted; Get returned %q", state)
	}
	// Touch entry 2 to promote it; the next Put should evict 3
	// (the new LRU), not 2.
	c.Get(responseCacheSampleKey(2))
	c.Put(responseCacheSampleKey(4), 200, nil, bytes.Repeat([]byte("d"), 80), now.Add(time.Minute), now.Add(2*time.Minute), ruleAct)
	if state, _ := c.Get(responseCacheSampleKey(2)); state != "fresh" {
		t.Errorf("promoted entry should still be present; Get returned %q", state)
	}
	if state, _ := c.Get(responseCacheSampleKey(3)); state != "" {
		t.Errorf("3 (LRU after promotion of 2) should have been evicted; Get returned %q", state)
	}
}

// TestResponseCache_PutBeyondMaxBytes_BodyTooLarge_Rejected
// pins the boundary condition where the new entry's body is
// larger than the entire maxBytes ceiling. Even after
// evicting everything, the entry cannot fit; the store must
// reject the Put and stay empty (NOT partially populated).
func TestResponseCache_PutBeyondMaxBytes_BodyTooLarge_Rejected(t *testing.T) {
	c := NewResponseCacheWithClock(100, time.Now)
	now := time.Now()
	ruleAct := &state.EdgeRuleCacheAction{}
	if c.Put(responseCacheSampleKey(0), 200, nil, bytes.Repeat([]byte("x"), 200), now.Add(time.Minute), now.Add(2*time.Minute), ruleAct) {
		t.Fatal("Put of a body larger than maxBytes returned true, want false")
	}
	if c.Len() != 0 {
		t.Errorf("Len = %d, want 0", c.Len())
	}
	if c.Bytes() != 0 {
		t.Errorf("Bytes = %d, want 0", c.Bytes())
	}
}

// TestResponseCache_InvalidateByApp_DropsOnlyMatching pins the
// per-app invalidation surface: only entries with the matching
// AppID are dropped. The store's other entries remain so a
// neighbouring app does not pay a cold-boot penalty on a
// neighbouring app's rule change.
func TestResponseCache_InvalidateByApp_DropsOnlyMatching(t *testing.T) {
	c := NewResponseCacheWithClock(DefaultResponseCacheMaxBytes, time.Now)
	now := time.Now()
	ruleAct := &state.EdgeRuleCacheAction{MaxAgeSeconds: 60}
	c.Put(responseCacheSampleKey(1), 200, nil, []byte("a"), now.Add(time.Minute), now.Add(2*time.Minute), ruleAct)
	c.Put(responseCacheSampleKey(2), 200, nil, []byte("b"), now.Add(time.Minute), now.Add(2*time.Minute), ruleAct)
	c.InvalidateByApp("app-1")
	if state, _ := c.Get(responseCacheSampleKey(1)); state != "" {
		t.Errorf("app-1 entry should be evicted; Get returned %q", state)
	}
	if state, _ := c.Get(responseCacheSampleKey(2)); state != "fresh" {
		t.Errorf("app-2 entry should remain; Get returned %q", state)
	}
}

func TestResponseCache_InvalidateByAppPath(t *testing.T) {
	c := NewResponseCacheWithClock(DefaultResponseCacheMaxBytes, time.Now)
	now := time.Now()
	ruleAct := &state.EdgeRuleCacheAction{MaxAgeSeconds: 60}
	keys := []CacheKey{
		{AppID: "app-1", Method: "GET", NormalizedPath: "/products/1"},
		{AppID: "app-1", Method: "GET", NormalizedPath: "/users/1"},
		{AppID: "app-2", Method: "GET", NormalizedPath: "/products/1"},
	}
	for i := range keys {
		keys[i].RuleID = fmt.Sprintf("rule-%d", i)
		if !c.Put(keys[i], 200, nil, []byte("body"), now.Add(time.Minute), now.Add(2*time.Minute), ruleAct) {
			t.Fatalf("Put(%d) failed", i)
		}
	}
	if err := c.InvalidateByAppPath("app-1", "/products/*"); err != nil {
		t.Fatalf("InvalidateByAppPath: %v", err)
	}
	if state, _ := c.Get(keys[0]); state != "" {
		t.Errorf("matching app path state = %q, want miss", state)
	}
	if state, _ := c.Get(keys[1]); state != "fresh" {
		t.Errorf("non-matching app path state = %q, want fresh", state)
	}
	if state, _ := c.Get(keys[2]); state != "fresh" {
		t.Errorf("other app path state = %q, want fresh", state)
	}
	if err := c.InvalidateByAppPath("app-1", "["); err == nil {
		t.Fatal("invalid glob returned nil error")
	}
}

// adr: 122
func TestResponseCache_InvalidateByAppTagAcrossTiers(t *testing.T) {
	shared := &memorySharedResponseCache{entries: map[string]*cacheEntry{}}
	c := NewResponseCacheWithClock(DefaultResponseCacheMaxBytes, time.Now).WithSharedStore(shared)
	now := time.Now()
	keys := []CacheKey{
		{AppID: "app-1", RuleID: "tagged", NormalizedPath: "/products/1"},
		{AppID: "app-1", RuleID: "other", NormalizedPath: "/products/2"},
		{AppID: "app-2", RuleID: "tagged", NormalizedPath: "/products/1"},
	}
	for i, key := range keys {
		tags := []string{"other"}
		if i != 1 {
			tags = []string{"product:42"}
		}
		if !c.PutWithWindowsAndTags(key, 200, nil, []byte("body"), now.Add(time.Minute), now.Add(time.Minute), now.Add(time.Minute), nil, tags) {
			t.Fatalf("Put(%d) failed", i)
		}
	}
	if err := c.InvalidateByAppTag("app-1", "Product:42"); err != nil {
		t.Fatal(err)
	}
	for i, key := range keys {
		want := "fresh"
		if i == 0 {
			want = ""
		}
		if got, _ := c.Get(key); got != want {
			t.Errorf("Get(%d) = %q, want %q", i, got, want)
		}
		_, inShared := shared.entries[key.String()]
		if inShared != (i != 0) {
			t.Errorf("shared entry %d present = %v", i, inShared)
		}
	}
	if err := c.InvalidateByAppTag("app-1", "bad tag"); err == nil {
		t.Fatal("invalid tag accepted")
	}
}

// TestResponseCache_PutOverwrite_SameKey pins the
// double-insert race: if two threads call Put for the same
// key (e.g. two cold-boot threads serving the same path),
// the second Put must replace the first without leaking the
// first's bytes into the running counter.
func TestResponseCache_PutOverwrite_SameKey(t *testing.T) {
	c := NewResponseCacheWithClock(DefaultResponseCacheMaxBytes, time.Now)
	now := time.Now()
	k := responseCacheSampleKey(0)
	ruleAct := &state.EdgeRuleCacheAction{MaxAgeSeconds: 60}
	c.Put(k, 200, nil, bytes.Repeat([]byte("a"), 200), now.Add(time.Minute), now.Add(2*time.Minute), ruleAct)
	firstBytes := c.Bytes()
	c.Put(k, 200, nil, bytes.Repeat([]byte("b"), 100), now.Add(time.Minute), now.Add(2*time.Minute), ruleAct)
	if c.Bytes() != firstBytes-100 {
		t.Errorf("Bytes = %d, want %d (Put on same key must reclaim the prior entry's bytes)", c.Bytes(), firstBytes-100)
	}
	if c.Len() != 1 {
		t.Errorf("Len = %d, want 1", c.Len())
	}
	state, entry := c.Get(k)
	if state != "fresh" {
		t.Errorf("Get state = %q, want fresh", state)
	}
	if !bytes.Equal(entry.body, bytes.Repeat([]byte("b"), 100)) {
		t.Errorf("body = %q, want 100 b's", entry.body)
	}
}

// TestResponseCache_ConcurrentPutNoLeak pins the
// race-detector property: a parallel wave of Puts that
// collectively exceeds the byte ceiling must not grow the
// store past the ceiling. The LRU eviction + the running
// byte counter are the load-bearing safety against a memory
// explosion under concurrent cold-boot traffic.
func TestResponseCache_ConcurrentPutNoLeak(t *testing.T) {
	c := NewResponseCacheWithClock(4096, time.Now)
	now := time.Now()
	ruleAct := &state.EdgeRuleCacheAction{MaxAgeSeconds: 60}
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			k := responseCacheSampleKey(i)
			body := bytes.Repeat([]byte{byte(i)}, 32)
			c.Put(k, 200, nil, body, now.Add(time.Minute), now.Add(2*time.Minute), ruleAct)
		}(i)
	}
	wg.Wait()
	if c.Len() == 0 || c.Bytes() > 4096 {
		t.Errorf("Len = %d, Bytes = %d; concurrent Puts must retain entries within the 4096-byte ceiling", c.Len(), c.Bytes())
	}
}

// TestResponseCache_HashCacheKey_Stable pins the hash helper's
// stability: two calls with the same values produce the same
// digest. A future refactor that re-orders or re-hashes the
// input would silently invalidate the entire cache.
func TestResponseCache_HashCacheKey_Stable(t *testing.T) {
	a := HashCacheKey([]string{"en-US", "fr-FR"})
	b := HashCacheKey([]string{"en-US", "fr-FR"})
	if a != b {
		t.Errorf("HashCacheKey not stable: %x != %x", a, b)
	}
	c := HashCacheKey([]string{"fr-FR", "en-US"})
	if a == c {
		t.Error("HashCacheKey should depend on order (the applier pre-sorts, but the helper must still distinguish for documentation purposes)")
	}
}

// TestResponseCache_PerEntryCap pins the constant so a future
// "let's loosen" refactor is forced to update this test
// (which lists the user impact in its docstring).
func TestResponseCache_PerEntryCap(t *testing.T) {
	if ResponseCachePerEntryMaxBytes != 1*1024*1024 {
		t.Errorf("ResponseCachePerEntryMaxBytes = %d, want 1 MiB; the plan commits to \"bodies ≤ 1 MiB\" and loosening it lets a single misconfigured rule pin the gateway's resident memory", ResponseCachePerEntryMaxBytes)
	}
}

// TestResponseCache_DefaultMaxBytes pins the platform-wide
// ceiling. 64 MiB matches pkg/gateway/routes.go's route-cache
// posture.
func TestResponseCache_DefaultMaxBytes(t *testing.T) {
	if DefaultResponseCacheMaxBytes != 64*1024*1024 {
		t.Errorf("DefaultResponseCacheMaxBytes = %d, want 64 MiB", DefaultResponseCacheMaxBytes)
	}
}
