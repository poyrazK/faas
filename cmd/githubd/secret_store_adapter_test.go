package main

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/sealdomain"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestWebhookSecretFromRow(t *testing.T) {
	fleet, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	other, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	secret := []byte("0123456789abcdef0123456789abcdef")
	sealed, err := sealdomain.SealGithubWebhookSecret([]*agekey.Recipient{fleet.Recipient()}, secret)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		row        state.GithubWebhookSecret
		identities []*agekey.Identity
		want       string
		wantErr    bool
	}{
		{"sealed copy wins over the plaintext column", state.GithubWebhookSecret{Value: []byte("stale-plaintext-value"), Sealed: sealed}, []*agekey.Identity{fleet}, string(secret), false},
		{"row written before the sealed copy", state.GithubWebhookSecret{Value: secret}, []*agekey.Identity{fleet}, string(secret), false},
		{"row written without plaintext", state.GithubWebhookSecret{Sealed: sealed}, []*agekey.Identity{fleet}, string(secret), false},
		{"sealed copy that does not open fails closed", state.GithubWebhookSecret{Value: secret, Sealed: sealed}, []*agekey.Identity{other}, "", true},
		{"sealed copy without an identity fails closed", state.GithubWebhookSecret{Value: secret, Sealed: sealed}, nil, "", true},
		{"empty row is not found", state.GithubWebhookSecret{}, []*agekey.Identity{fleet}, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := webhookSecretFromRow(tc.row, tc.identities)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("webhookSecretFromRow = %q, want an error", got)
				}
				return
			}
			if err != nil || string(got) != tc.want {
				t.Fatalf("webhookSecretFromRow = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}
