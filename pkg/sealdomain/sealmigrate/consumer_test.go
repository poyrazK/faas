package sealmigrate_test

import (
	"bytes"
	"context"
	"sort"
	"testing"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sealdomain"
	"github.com/onebox-faas/faas/pkg/sealdomain/sealmigrate"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

// consumerCredentials is an in-memory set of stored consumer credentials,
// keyed by consumer id + "/" + name.
type consumerCredentials struct {
	rows map[string]state.ConsumerSealedCredential
	// replace names a row the consumer replaces between list and write.
	replace string
}

func (f *consumerCredentials) ListConsumerSealedCredentials(_ context.Context, afterConsumerID, afterName string, limit int) ([]state.ConsumerSealedCredential, error) {
	after := afterConsumerID + "/" + afterName
	var out []state.ConsumerSealedCredential
	for k, c := range f.rows {
		if afterConsumerID == "" || k > after {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ConsumerID+"/"+out[i].Name < out[j].ConsumerID+"/"+out[j].Name
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *consumerCredentials) ResealConsumerCredential(_ context.Context, c state.ConsumerSealedCredential, sealed []byte, kid string) (bool, error) {
	k := c.ConsumerID + "/" + c.Name
	if k == f.replace {
		f.replace = ""
		return false, nil
	}
	row, ok := f.rows[k]
	if !ok || !bytes.Equal(row.Sealed, c.Sealed) {
		return false, nil
	}
	row.Sealed, row.KeyID = sealed, kid
	f.rows[k] = row
	return true, nil
}

func sealConsumerValue(t *testing.T, to *agekey.Identity, accountID, consumerID, name, value string) []byte {
	t.Helper()
	b, err := secretbox.SealBytes(to.Recipient(), api.ConsumerCredentialNamespace(accountID, consumerID, name), []byte(value),
		api.ConsumerCredentialValueMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// adr: 20261206150000
func TestMigrateConsumerRotation(t *testing.T) {
	current, previous, stranger := mustIdentity(t), mustIdentity(t), mustIdentity(t)
	row := func(to *agekey.Identity, consumer, name string) state.ConsumerSealedCredential {
		return state.ConsumerSealedCredential{AccountID: "a1", ConsumerID: consumer, Name: name,
			Sealed: sealConsumerValue(t, to, "a1", consumer, name, "sk-"+consumer+name), KeyID: to.Recipient().String()}
	}
	// c4's envelope was sealed for c1: a value copied between rows must not
	// be re-sealed under the row's namespace.
	copied := row(previous, "c1", "api_key")
	copied.ConsumerID = "c4"
	f := &consumerCredentials{rows: map[string]state.ConsumerSealedCredential{
		"c1/api_key": row(previous, "c1", "api_key"),
		"c1/org_id":  row(previous, "c1", "org_id"),
		"c2/api_key": row(current, "c2", "api_key"),
		"c3/api_key": row(stranger, "c3", "api_key"),
		"c4/api_key": copied,
		"c5/api_key": row(previous, "c5", "api_key"),
	}, replace: "c5/api_key"}
	ctx := context.Background()

	check, err := sealmigrate.CheckConsumer(ctx, f, current, []*agekey.Identity{previous})
	if err != nil {
		t.Fatal(err)
	}
	if check.Pending != 3 || check.Current != 1 || check.Failed != 2 || check.Resealed != 0 {
		t.Fatalf("check = %+v, want 3 pending, 1 current, 2 failed", check)
	}

	report, err := sealmigrate.MigrateConsumer(ctx, f, current, []*agekey.Identity{previous})
	if err != nil {
		t.Fatal(err)
	}
	want := sealmigrate.MigrationReport{Domain: sealdomain.Consumer, Target: current.Recipient().String(),
		Scanned: 6, Resealed: 2, Current: 1, Changed: 1, Failed: 2}
	if report != want {
		t.Fatalf("report = %+v, want %+v", report, want)
	}
	for _, k := range []string{"c1/api_key", "c1/org_id"} {
		got := f.rows[k]
		if got.KeyID != current.Recipient().String() {
			t.Fatalf("%s key id = %q, want the current recipient", k, got.KeyID)
		}
		ns, plain, err := secretbox.OpenBytes(current, got.Sealed)
		if err != nil || ns != api.ConsumerCredentialNamespace("a1", got.ConsumerID, got.Name) || string(plain) != "sk-"+got.ConsumerID+got.Name {
			t.Fatalf("%s current open = %q %q, %v", k, ns, plain, err)
		}
		if _, _, err := secretbox.OpenBytes(previous, got.Sealed); err == nil {
			t.Fatalf("%s still opens with the previous identity", k)
		}
	}

	again, err := sealmigrate.MigrateConsumer(ctx, f, current, []*agekey.Identity{previous})
	if err != nil {
		t.Fatal(err)
	}
	if again.Resealed != 1 || again.Current != 3 {
		t.Fatalf("second run = %+v, want the concurrently replaced row re-sealed and three current", again)
	}
	if _, err := sealmigrate.MigrateConsumer(ctx, f, current, nil); err == nil {
		t.Fatal("a re-seal without the previous identity ran")
	}
}
