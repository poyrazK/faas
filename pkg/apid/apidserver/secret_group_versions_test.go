// adr: 20261130214124
package apidserver_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// A group key's history lists earlier values without them; undo copies the
// previous envelope back (and a second undo swaps back), restores an
// unset key, and is refused once the history is purged.
func TestPersonalSecretGroupHistoryUndo(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	store, acct, ctx := *e.Store(), *e.Acct(), t.Context()
	identity, err := agekey.GenerateClassicIdentity()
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
	// Listings carry no ciphertext, so the envelope a write replaced is
	// read from the newest retained version.
	replaced := func() string {
		t.Helper()
		versions, err := store.ListSecretGroupValueVersions(ctx, acct.ID, "stripe", "STRIPE_KEY")
		if err != nil || len(versions) == 0 {
			t.Fatalf("versions = %+v, %v", versions, err)
		}
		return string(versions[0].Ciphertext)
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
	if out := undo(http.StatusOK); out.Restored.Version != 1 || out.Value.Version != 3 || replaced() != "sealed-2" {
		t.Fatalf("undo = %+v, replaced %q; want v1 restored as v3 over sealed-2", out, replaced())
	}
	// The second undo replaces v3, so v3's envelope shows what the first
	// undo restored.
	if out := undo(http.StatusOK); out.Restored.Version != 2 || replaced() != "sealed-1" {
		t.Fatalf("second undo = %+v, replaced %q; want v2 back over v1's envelope", out, replaced())
	}

	if rec := e.Do(t, http.MethodDelete, base, nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("unset = %d %s", rec.Code, rec.Body)
	}
	if got := replaced(); got != "sealed-2" {
		t.Fatalf("unset kept %q, want the second undo's sealed-2", got)
	}
	if out := undo(http.StatusOK); out.Restored.ReplacedBy != "delete" || out.Restored.Version != 4 {
		t.Fatalf("undo of an unset key = %+v, want v4 (removed by unset) back", out)
	}
	if rec := e.Do(t, http.MethodDelete, base+"?purge_history=true", nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("unset --purge-history = %d %s", rec.Code, rec.Body)
	}
	undo(http.StatusNotFound)
	rec = e.Do(t, http.MethodGet, base+"/versions", nil, nil)
	history = api.SecretGroupValueVersionsResponse{}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &history) != nil || history.Current != nil || len(history.Versions) != 0 {
		t.Fatalf("versions after purge = %d %s", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodGet, "/v1/secret-groups/missing/values/STRIPE_KEY/versions", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("versions of a missing group = %d %s", rec.Code, rec.Body)
	}

	// A purge retried after the key is already gone still purges, as after a
	// purge that failed once the key was removed.
	set("sealed-3", "h3")
	if rec := e.Do(t, http.MethodDelete, base, nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("unset = %d %s", rec.Code, rec.Body)
	}
	if got := replaced(); got != "sealed-3" {
		t.Fatalf("unset kept %q, want sealed-3", got)
	}
	if rec := e.Do(t, http.MethodDelete, base+"?purge_history=true", nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("purge of a removed key = %d %s", rec.Code, rec.Body)
	}
	undo(http.StatusNotFound)
	if rec := e.Do(t, http.MethodDelete, base, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unset of a removed key without purge = %d %s, want 404", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodDelete, "/v1/secret-groups/missing/values/STRIPE_KEY?purge_history=true", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("purge in a missing group = %d %s, want 404", rec.Code, rec.Body)
	}
}

// DELETE …/values/{key}/versions destroys a group key's earlier values and
// keeps its current one (ADR-20261128195037, amendment 2026-12-07).
func TestSecretGroupHistoryPurgeKeepsTheCurrentValue(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	store, acct, ctx := *e.Store(), *e.Acct(), t.Context()
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if rec := e.Do(t, http.MethodPost, "/v1/secret-groups", api.CreateSecretGroupRequest{Name: "stripe"}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	for _, v := range []string{"sealed-1", "sealed-2", "sealed-3"} {
		if _, err := store.SetSecretGroupValue(ctx, "stripe", state.SecretGroupValue{AccountID: acct.ID, Key: "STRIPE_KEY",
			Ciphertext: []byte(v), Kid: identity.Recipient().String(), ValueHash: "h-" + v}, 10); err != nil {
			t.Fatal(err)
		}
	}
	base := "/v1/secret-groups/stripe/values/STRIPE_KEY"
	rec := e.Do(t, http.MethodDelete, base+"/versions", nil, nil)
	var out api.SecretHistoryPurgeResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.Purged != 2 || out.Group != "stripe" || out.Key != "STRIPE_KEY" {
		t.Fatalf("purge = %d %s, want 2 purged", rec.Code, rec.Body)
	}
	rec = e.Do(t, http.MethodGet, base+"/versions", nil, nil)
	var history api.SecretGroupValueVersionsResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &history) != nil || history.Current == nil || history.Current.Version != 3 || len(history.Versions) != 0 {
		t.Fatalf("versions after purge = %d %s, want current v3 and no history", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodPost, base+"/undo", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("undo after purge = %d %s, want 404", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodDelete, "/v1/secret-groups/missing/values/STRIPE_KEY/versions", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("purge in a missing group = %d %s, want 404", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodDelete, "/v1/secret-groups/stripe/values/bad-key!/versions", nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("purge of an invalid key = %d %s, want 400", rec.Code, rec.Body)
	}
}
