package api

import "testing"

func TestEdgeRuleCacheActionValidatesStaleWhileRevalidate(t *testing.T) {
	action := &EdgeRuleCacheAction{
		MaxAgeSeconds:               30,
		StaleWhileRevalidateSeconds: ResponseCacheStaleWhileRevalidateMaxSeconds + 1,
		StaleIfErrorSeconds:         60,
	}
	if problem := action.Validate(); problem == nil {
		t.Fatal("Validate accepted stale_while_revalidate_seconds above the platform cap")
	}

	action.StaleWhileRevalidateSeconds = 30
	if problem := action.Validate(); problem != nil {
		t.Fatalf("Validate rejected bounded stale-while-revalidate: %v", problem)
	}
}

func TestEdgeRuleCacheActionValidatesRefreshOnlyWhenAwake(t *testing.T) {
	action := &EdgeRuleCacheAction{MaxAgeSeconds: 30, RefreshOnlyWhenAwake: true}
	if problem := action.Validate(); problem == nil {
		t.Fatal("refresh-only-when-awake requires a revalidation window")
	}
	action.StaleWhileRevalidateSeconds = 120
	action.StaleIfErrorSeconds = 300
	if problem := action.Validate(); problem == nil {
		t.Fatal("stale-on-error would extend the allowed response age")
	}
	action.StaleIfErrorSeconds = 0
	if problem := action.Validate(); problem != nil {
		t.Fatalf("Validate rejected a bounded refresh-only-when-awake action: %v", problem)
	}
}
