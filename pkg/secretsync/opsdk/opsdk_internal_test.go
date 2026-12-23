package opsdk

import (
	"context"
	"errors"
	"fmt"
	"testing"

	onepassword "github.com/1password/onepassword-sdk-go"

	"github.com/onebox-faas/faas/pkg/secretsync"
)

// Only a refused token reads as an auth failure; an outage must not count
// toward disabling the sync.
func TestRefusedTokenAndClassify(t *testing.T) {
	for msg, want := range map[string]bool{
		"error initializing client: invalid service account token": true,
		"Unauthorized":                     true,
		"failed to initialize plugin: oom": false,
		"dial tcp: i/o timeout":            false,
		context.DeadlineExceeded.Error():   false,
	} {
		if got := refusedToken(errors.New(msg)); got != want {
			t.Fatalf("%q: refused = %v, want %v", msg, got, want)
		}
	}
	if code := secretsync.ErrorCode(classify(fmt.Errorf("x: %w", &onepassword.RateLimitExceededError{}), secretsync.CodeProviderUnavailable)); code != secretsync.CodeProviderRateLimited {
		t.Fatalf("rate limit = %s", code)
	}
}
