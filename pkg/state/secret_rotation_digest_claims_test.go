// adr: 20261205144951
package state_test

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestMemSecretRotationDigestClaims(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	week := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	at := time.Date(2026, 12, 7, 1, 0, 0, 0, time.UTC)
	claim := state.SecretRotationDigestClaim{OwnerAccountID: "o", RecipientAccountID: "r", WeekStart: week, MailedAt: at}
	steps := []struct {
		name string
		run  func() (bool, error)
		want bool
	}{
		{"first claim", func() (bool, error) { return store.ClaimSecretRotationDigest(ctx, claim) }, true},
		{"second claim refused", func() (bool, error) { return store.ClaimSecretRotationDigest(ctx, claim) }, false},
		{"release of another claim time keeps it", func() (bool, error) {
			other := claim
			other.MailedAt = at.Add(time.Second)
			if err := store.ReleaseSecretRotationDigest(ctx, other); err != nil {
				return false, err
			}
			return store.ClaimSecretRotationDigest(ctx, claim)
		}, false},
		{"claim after release", func() (bool, error) {
			if err := store.ReleaseSecretRotationDigest(ctx, claim); err != nil {
				return false, err
			}
			return store.ClaimSecretRotationDigest(ctx, claim)
		}, true},
	}
	for _, step := range steps {
		got, err := step.run()
		if err != nil || got != step.want {
			t.Fatalf("%s = %v, %v; want %v", step.name, got, err, step.want)
		}
	}
	bad := claim
	bad.WeekStart = week.AddDate(0, 0, 1)
	if _, err := store.ClaimSecretRotationDigest(ctx, bad); err == nil {
		t.Fatal("claim for a week not starting on Monday accepted")
	}
}
