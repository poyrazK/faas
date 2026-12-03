// adr: 20261130214124
package state_test

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

type secretGroupTestStore interface {
	state.SecretGroupStore
	state.SecretRekeyStore
	CreateAccount(context.Context, string, api.Plan) (state.Account, error)
}

func TestSecretGroupStores(t *testing.T) {
	for _, backend := range []string{"mem", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var s secretGroupTestStore = state.NewMemStore()
			if backend == "postgres" {
				s = state.NewPgStore(pgtest.OpenMigrated(t))
			}
			account, err := s.CreateAccount(ctx, "secret-groups-"+backend+"@example.test", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			other, err := s.CreateAccount(ctx, "secret-groups-other-"+backend+"@example.test", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			oldKey, newKey := newAgeRecipient(t), newAgeRecipient(t)
			value := func(key, hash string) state.SecretGroupValue {
				return state.SecretGroupValue{AccountID: account.ID, Key: key, Ciphertext: []byte("sealed-" + hash), Kid: oldKey, ValueHash: hash}
			}

			if _, err := s.CreateSecretGroup(ctx, state.SecretGroup{AccountID: account.ID, Name: "Bad_Name"}, 2); !errors.Is(err, state.ErrInvalidArgument) {
				t.Fatalf("bad name = %v, want invalid", err)
			}
			group, err := s.CreateSecretGroup(ctx, state.SecretGroup{AccountID: account.ID, Name: "stripe-live", CreatedBy: account.ID}, 2)
			if err != nil || group.ID == "" || group.Name != "stripe-live" || group.CreatedBy != account.ID {
				t.Fatalf("create = %+v, %v", group, err)
			}
			if _, err := s.CreateSecretGroup(ctx, state.SecretGroup{AccountID: account.ID, Name: "stripe-live"}, 2); !errors.Is(err, state.ErrConflict) {
				t.Fatalf("duplicate = %v, want conflict", err)
			}
			if _, err := s.CreateSecretGroup(ctx, state.SecretGroup{AccountID: other.ID, Name: "stripe-live"}, 2); err != nil {
				t.Fatalf("same name for another owner = %v", err)
			}
			if _, err := s.CreateSecretGroup(ctx, state.SecretGroup{AccountID: account.ID, Name: "sentry"}, 2); err != nil {
				t.Fatal(err)
			}
			if _, err := s.CreateSecretGroup(ctx, state.SecretGroup{AccountID: account.ID, Name: "smtp"}, 2); !errors.Is(err, state.ErrSecretGroupLimit) {
				t.Fatalf("third group at a limit of 2 = %v, want the limit", err)
			}

			first, err := s.SetSecretGroupValue(ctx, "stripe-live", value("STRIPE_KEY", "aa01"), 2)
			if err != nil || first.SecretVersion != 1 || len(first.Ciphertext) != 0 || first.GroupID != group.ID {
				t.Fatalf("first write = %+v, %v", first, err)
			}
			second, err := s.SetSecretGroupValue(ctx, "stripe-live", value("STRIPE_KEY", "aa02"), 2)
			if err != nil || second.SecretVersion != 2 || !second.CreatedAt.Equal(first.CreatedAt) {
				t.Fatalf("rewrite = %+v, %v; want version 2 and the original created_at", second, err)
			}
			if _, err := s.SetSecretGroupValue(ctx, "stripe-live", value("STRIPE_WEBHOOK", "bb01"), 2); err != nil {
				t.Fatal(err)
			}
			if _, err := s.SetSecretGroupValue(ctx, "stripe-live", value("THIRD", "cc01"), 2); !errors.Is(err, state.ErrSecretGroupKeyLimit) {
				t.Fatalf("third key at a limit of 2 = %v, want the limit", err)
			}
			foreign := value("STRIPE_KEY", "dd01")
			foreign.AccountID = other.ID
			if _, err := s.SetSecretGroupValue(ctx, "sentry", foreign, 2); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("writing another owner's group = %v, want not found", err)
			}
			if _, err := s.SetSecretGroupValue(ctx, "missing", value("K", "ee01"), 2); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("missing group = %v, want not found", err)
			}

			got, err := s.GetSecretGroup(ctx, account.ID, "stripe-live")
			if err != nil || got.KeyCount != 2 {
				t.Fatalf("get = %+v, %v; want 2 keys", got, err)
			}
			listed, err := s.ListSecretGroupValues(ctx, account.ID, "stripe-live")
			if err != nil || len(listed) != 2 || listed[0].Key != "STRIPE_KEY" || listed[0].SecretVersion != 2 {
				t.Fatalf("values = %+v, %v", listed, err)
			}
			for _, row := range listed {
				if len(row.Ciphertext) != 0 {
					t.Fatalf("a listing carried ciphertext: %+v", row)
				}
			}
			groups, err := s.ListSecretGroups(ctx, account.ID)
			if err != nil || len(groups) != 2 || groups[0].Name != "sentry" || groups[1].KeyCount != 2 {
				t.Fatalf("groups = %+v, %v", groups, err)
			}

			// A master-key reseal swaps kid and ciphertext without a new version.
			docs, err := s.ListSecretRekeyDocuments(ctx, newKey, "", 100)
			if err != nil {
				t.Fatal(err)
			}
			var doc *state.SecretRekeyDocument
			for i := range docs {
				if docs[i].Kind == "group" && docs[i].ID == account.ID+"/"+group.ID+"/STRIPE_KEY" {
					doc = &docs[i]
				}
			}
			if doc == nil {
				t.Fatalf("rekey documents %+v lack the group value", docs)
			}
			if usage, err := s.SecretEncryptionKeyUsage(ctx, oldKey); err != nil || usage.LiveSecrets != 2 {
				t.Fatalf("usage of the old key = %+v, %v; want both group values", usage, err)
			}
			if err := s.RetireSecretEncryptionKey(ctx, oldKey); !errors.Is(err, state.ErrConflict) {
				t.Fatalf("retiring a key group values use = %v, want a conflict", err)
			}
			resealed, err := state.TransformSecretRekeyDocument(*doc, func(e state.SecretRekeyEnvelope) (state.SecretRekeyEnvelope, error) {
				e.Kid, e.Ciphertext = newKey, []byte("resealed")
				return e, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.CompareAndSwapSecretRekeyDocument(ctx, *doc, resealed); err != nil {
				t.Fatalf("reseal = %v", err)
			}
			if err := s.CompareAndSwapSecretRekeyDocument(ctx, *doc, resealed); !errors.Is(err, state.ErrConflict) {
				t.Fatalf("a stale reseal = %v, want a conflict", err)
			}
			listed, _ = s.ListSecretGroupValues(ctx, account.ID, "stripe-live")
			if listed[0].Kid != newKey || listed[0].SecretVersion != 2 || listed[0].ValueHash != "aa02" {
				t.Fatalf("resealed row = %+v, want the new kid and the same version and value", listed[0])
			}

			if err := s.DeleteSecretGroupValue(ctx, account.ID, "stripe-live", "STRIPE_WEBHOOK"); err != nil {
				t.Fatal(err)
			}
			if err := s.DeleteSecretGroupValue(ctx, account.ID, "stripe-live", "STRIPE_WEBHOOK"); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("second unset = %v, want not found", err)
			}
			if err := s.DeleteSecretGroup(ctx, other.ID, "sentry"); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("deleting another owner's group = %v, want not found", err)
			}
			if err := s.DeleteSecretGroup(ctx, account.ID, "stripe-live"); err != nil {
				t.Fatal(err)
			}
			if _, err := s.ListSecretGroupValues(ctx, account.ID, "stripe-live"); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("values of a deleted group = %v, want not found", err)
			}
			if usage, err := s.SecretEncryptionKeyUsage(ctx, newKey); err != nil || usage.LiveSecrets != 0 {
				t.Fatalf("usage after delete = %+v, %v; want the values gone with the group", usage, err)
			}
		})
	}
}
