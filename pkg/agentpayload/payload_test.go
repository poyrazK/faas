package agentpayload

import (
	"bytes"
	"context"
	"testing"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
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

// The columns that store these payloads leave 1 KiB for a classic envelope
// and api.SealedHybridOverheadBytes for a hybrid one (ADR-20261203090749 §4).
// Two recipients are the most a rotation writes to.
func TestPayloadEnvelopeFitsColumnCaps(t *testing.T) {
	for _, tc := range []struct {
		kind agekey.Kind
		room int
	}{{agekey.Classic, 1024}, {agekey.Hybrid, 1024 + api.SealedHybridOverheadBytes}} {
		var recipients []*agekey.Recipient
		for range 2 {
			id, err := agekey.Generate(tc.kind)
			if err != nil {
				t.Fatal(err)
			}
			recipients = append(recipients, id.Recipient())
		}
		keys := Keys{Recipients: func() ([]*agekey.Recipient, error) { return recipients, nil }}
		for _, limit := range []int{768, 1024, 2048, 6656} {
			sealed, err := keys.Seal("validation-errors", bytes.Repeat([]byte("x"), limit), limit, "account", "record")
			if err != nil {
				t.Fatal(err)
			}
			if len(sealed) > limit+tc.room {
				t.Errorf("%s: %d-byte body sealed to %d bytes, over %d", tc.kind, limit, len(sealed), limit+tc.room)
			}
		}
	}
}
