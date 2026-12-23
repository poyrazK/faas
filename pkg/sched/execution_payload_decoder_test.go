// adr: 171 — authenticated execution payloads stay bound to the scheduler's
// selected host identity before one-shot dispatch.

package sched_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/executionpayload"
	"github.com/onebox-faas/faas/pkg/sched"
)

func TestNewAgeExecutionPayloadDecoderUsesAuthenticatedEnvelope(t *testing.T) {
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := executionpayload.Seal(identity.Recipient(), "return input", json.RawMessage(`{"ok":true}`))
	if err != nil {
		t.Fatal(err)
	}
	decode := sched.NewAgeExecutionPayloadDecoder([]*agekey.Identity{identity})
	if decode == nil {
		t.Fatal("decoder is nil")
	}
	source, input, err := decode(context.Background(), sealed, identity.Recipient().String())
	if err != nil || source != "return input" || string(input) != `{"ok":true}` {
		t.Fatalf("decoded payload = %q/%s, err=%v", source, input, err)
	}
	if _, _, err := decode(context.Background(), sealed, "wrong-kid"); !errors.Is(err, executionpayload.ErrKIDMismatch) {
		t.Fatalf("wrong kid error = %v", err)
	}
}

func TestNewAgeExecutionPayloadDecoderRequiresIdentities(t *testing.T) {
	if got := sched.NewAgeExecutionPayloadDecoder(nil); got != nil {
		t.Fatal("nil identities produced an active decoder")
	}
}
