package secretsync_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/onebox-faas/faas/pkg/secretsync"
)

type fakeOP struct {
	vaults []secretsync.OnePasswordRef
	items  map[string][]secretsync.OnePasswordRef // by vault ID
	fields map[string][]secretsync.OnePasswordField
	err    error
	reads  []string
}

func (f *fakeOP) ListVaults(context.Context) ([]secretsync.OnePasswordRef, error) {
	return f.vaults, f.err
}

func (f *fakeOP) ListItems(_ context.Context, vaultID string) ([]secretsync.OnePasswordRef, error) {
	return f.items[vaultID], nil
}

func (f *fakeOP) ItemFields(_ context.Context, vaultID, itemID string) ([]secretsync.OnePasswordField, error) {
	f.reads = append(f.reads, vaultID+"/"+itemID)
	return f.fields[itemID], nil
}

func opReader(f *fakeOP, tokens *[]string) secretsync.OnePassword {
	return secretsync.OnePassword{Open: func(_ context.Context, token string) (secretsync.OnePasswordClient, error) {
		*tokens = append(*tokens, token)
		return f, nil
	}}
}

func newFakeOP() *fakeOP {
	return &fakeOP{
		vaults: []secretsync.OnePasswordRef{{ID: "v1", Title: "Production"}},
		items: map[string][]secretsync.OnePasswordRef{"v1": {
			{ID: "i1", Title: "stripe"}, {ID: "i2", Title: "twin"}, {ID: "i3", Title: "twin"}, {ID: "i4", Title: "empty"},
		}},
		fields: map[string][]secretsync.OnePasswordField{
			"i1": {{Label: "STRIPE_KEY", Value: "sk_live"}, {Label: "", Value: "unlabelled"}, {Label: "BLANK", Value: ""}, {Label: "A_WEBHOOK", Value: "whsec"}},
			"i4": {{Label: "BLANK", Value: ""}},
		},
	}
}

// Fetch finds the vault and item by title or ID and keeps fields with a
// label and a value, sorted, as `env import` does.
func TestOnePasswordFetch(t *testing.T) {
	f := newFakeOP()
	var tokens []string
	r := opReader(f, &tokens)
	for _, source := range []string{"op://Production/stripe", "op://v1/i1"} {
		got, err := r.Fetch(context.Background(), "ops_token", source)
		if err != nil {
			t.Fatalf("%s: %v", source, err)
		}
		if want := pairs("A_WEBHOOK", "whsec", "STRIPE_KEY", "sk_live"); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: pairs = %+v, want %+v", source, got, want)
		}
	}
	if len(tokens) != 2 || tokens[0] != "ops_token" {
		t.Fatalf("tokens = %v", tokens)
	}
}

func TestOnePasswordFetchErrors(t *testing.T) {
	for _, tc := range []struct {
		name, token, source, code string
		change                    func(*fakeOP)
	}{
		{"not a service account", "dp.st.x", "op://Production/stripe", secretsync.CodeProviderAuthFailed, nil},
		{"bad source", "ops_token", "doppler:shop/prd", secretsync.CodeSourceInvalid, nil},
		{"no such vault", "ops_token", "op://Staging/stripe", secretsync.CodeProviderNotFound, nil},
		{"no such item", "ops_token", "op://Production/github", secretsync.CodeProviderNotFound, nil},
		{"two items with the title", "ops_token", "op://Production/twin", secretsync.CodeSourceInvalid, nil},
		{"no usable fields", "ops_token", "op://Production/empty", secretsync.CodeSourceInvalid, nil},
		{"token reaches another vault", "ops_token", "op://Production/stripe", secretsync.CodeProviderAuthFailed, func(f *fakeOP) {
			f.vaults = append(f.vaults, secretsync.OnePasswordRef{ID: "v2", Title: "Personal"})
		}},
		{"rate limited", "ops_token", "op://Production/stripe", secretsync.CodeProviderRateLimited, func(f *fakeOP) {
			f.err = &secretsync.FetchError{Code: secretsync.CodeProviderRateLimited, Err: errors.New("slow down")}
		}},
		{"unknown error", "ops_token", "op://Production/stripe", secretsync.CodeProviderUnavailable, func(f *fakeOP) {
			f.err = errors.New("boom")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeOP()
			if tc.change != nil {
				tc.change(f)
			}
			var tokens []string
			_, err := opReader(f, &tokens).Fetch(context.Background(), tc.token, tc.source)
			if got := secretsync.ErrorCode(err); err == nil || got != tc.code {
				t.Fatalf("err = %v (code %q), want %s", err, got, tc.code)
			}
			if tc.name == "token reaches another vault" && len(f.reads) != 0 {
				t.Fatalf("read an item with an over-broad token: %v", f.reads)
			}
		})
	}
}

// A failed sign-in is an auth failure, and a bad token never signs in.
func TestOnePasswordSignIn(t *testing.T) {
	r := secretsync.OnePassword{Open: func(context.Context, string) (secretsync.OnePasswordClient, error) {
		return nil, errors.New("invalid service account token")
	}}
	if _, err := r.Fetch(context.Background(), "ops_bad", "op://Production/stripe"); secretsync.ErrorCode(err) != secretsync.CodeProviderAuthFailed {
		t.Fatalf("err = %v", err)
	}
	called := false
	r.Open = func(context.Context, string) (secretsync.OnePasswordClient, error) {
		called = true
		return newFakeOP(), nil
	}
	if _, err := r.Fetch(context.Background(), "", "op://Production/stripe"); err == nil || called {
		t.Fatalf("an empty token signed in: err = %v", err)
	}
}

func TestValidateOnePasswordToken(t *testing.T) {
	for token, ok := range map[string]bool{"ops_eyJ": true, "": false, "dp.st.x": false, "ops_a b": false} {
		if err := secretsync.ValidateOnePasswordToken(token); (err == nil) != ok {
			t.Fatalf("%q: err = %v, want ok=%v", token, err, ok)
		}
	}
}
