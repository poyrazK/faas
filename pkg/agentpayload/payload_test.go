package agentpayload

import (
	"bytes"
	"context"
	"testing"

	"github.com/onebox-faas/faas/pkg/agekey"
)

func TestPayloadBindingAndRotation(t *testing.T) {
	makeID := func() *agekey.Identity {
		id, err := agekey.GenerateClassicIdentity()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	old, current := makeID(), makeID()
	keys := Keys{
		Recipients: func() ([]*agekey.Recipient, error) {
			return []*agekey.Recipient{old.Recipient(), current.Recipient()}, nil
		},
		Identities: func(context.Context) []*agekey.Identity { return []*agekey.Identity{current} },
	}
	body := bytes.Repeat([]byte("x"), 2048)
	sealed, err := keys.Seal("webhook", body, len(body), "account", "record")
	if err != nil || len(sealed) > len(body)+1024 || bytes.Contains(sealed, body) {
		t.Fatalf("seal: %v, length %d", err, len(sealed))
	}
	raw, err := keys.Open(t.Context(), "webhook", sealed, "account", "record")
	if err != nil || !bytes.Equal(raw, body) {
		t.Fatal("round trip failed", err)
	}
	for _, ids := range [][]string{{"webhook", "other", "record"}, {"webhook", "account", "other"}, {"checkpoint", "account", "record"}} {
		if _, err = keys.Open(t.Context(), ids[0], sealed, ids[1:]...); err == nil {
			t.Fatal("accepted swapped payload", ids)
		}
	}
	if _, err = keys.Open(t.Context(), "webhook", body, "account", "record"); err == nil {
		t.Fatal("accepted plaintext")
	}
	if _, err = keys.Seal("webhook", body, len(body)-1, "account", "record"); err == nil {
		t.Fatal("accepted oversized plaintext")
	}
	var missing Keys
	if _, err = missing.Seal("webhook", body, len(body), "account", "record"); err == nil {
		t.Fatal("missing recipients")
	}
	if _, err = missing.Open(t.Context(), "webhook", sealed, "account", "record"); err == nil {
		t.Fatal("missing identities")
	}
}
