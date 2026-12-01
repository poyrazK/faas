// adr: 20261130214124
package apidserver_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"filippo.io/age"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// A group key's history lists earlier values without them; undo copies the
// previous envelope back (and a second undo goes back again), restores an
// unset key, and is refused once the history is purged.
func TestPersonalSecretGroupHistoryUndo(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	store, acct, ctx := *e.Store(), *e.Acct(), t.Context()
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	kid := identity.Recipient().String()
	if rec := e.Do(t, http.MethodPost, "/v1/secret-groups", api.CreateSecretGroupRequest{Name: "stripe"}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	// Values are seeded in the store: Setup configures no sealing key.
	set := func(value, hash string) {
		t.Helper()
		if _, err := store.SetSecretGroupValue(ctx, "stripe", state.SecretGroupValue{AccountID: acct.ID, Key: "STRIPE_KEY",
			Ciphertext: []byte(value), Kid: kid, ValueHash: hash}, 10); err != nil {
			t.Fatal(err)
		}
	}
	sealed := func() string {
		t.Helper()
		values, err := store.ListSecretGroupValues(ctx, acct.ID, "stripe")
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range values {
			if v.Key == "STRIPE_KEY" {
				return string(v.Ciphertext)
			}
		}
		return ""
	}
	base := "/v1/secret-groups/stripe/values/STRIPE_KEY"
	undo := func(want int) api.SecretGroupValueUndoResponse {
		t.Helper()
		rec := e.Do(t, http.MethodPost, base+"/undo", nil, nil)
		var out api.SecretGroupValueUndoResponse
		if rec.Code != want || (want == http.StatusOK && json.Unmarshal(rec.Body.Bytes(), &out) != nil) {
			t.Fatalf("undo = %d %s, want %d", rec.Code, rec.Body, want)
		}
		return out
	}

	set("sealed-1", "h1")
	undo(http.StatusNotFound)
	set("sealed-2", "h2")
	rec := e.Do(t, http.MethodGet, base+"/versions", nil, nil)
	var history api.SecretGroupValueVersionsResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &history) != nil || history.Current == nil ||
		history.Current.Version != 2 || len(history.Versions) != 1 || history.Versions[0].Version != 1 || history.Versions[0].ReplacedBy != "set" {
		t.Fatalf("versions = %d %s", rec.Code, rec.Body)
	}
	if out := undo(http.StatusOK); out.Restored.Version != 1 || out.Value.Version != 3 || sealed() != "sealed-1" {
		t.Fatalf("undo = %+v, sealed %q; want v1's envelope as v3", out, sealed())
	}
	if out := undo(http.StatusOK); out.Restored.Version != 2 || sealed() != "sealed-2" {
		t.Fatalf("second undo = %+v, sealed %q; want v2's envelope back", out, sealed())
	}

	if rec := e.Do(t, http.MethodDelete, base, nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("unset = %d %s", rec.Code, rec.Body)
	}
	if out := undo(http.StatusOK); out.Restored.ReplacedBy != "delete" || sealed() != "sealed-2" {
		t.Fatalf("undo of an unset key = %+v, sealed %q", out, sealed())
	}
	if rec := e.Do(t, http.MethodDelete, base+"?purge_history=true", nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("unset --purge-history = %d %s", rec.Code, rec.Body)
	}
	undo(http.StatusNotFound)
	rec = e.Do(t, http.MethodGet, base+"/versions", nil, nil)
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &history) != nil || history.Current != nil || len(history.Versions) != 0 {
		t.Fatalf("versions after purge = %d %s", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodGet, "/v1/secret-groups/missing/values/STRIPE_KEY/versions", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("versions of a missing group = %d %s", rec.Code, rec.Body)
	}
}
