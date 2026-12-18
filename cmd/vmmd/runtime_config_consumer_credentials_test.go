package main

// adr: 20261206150000 — the guest redeems a fetch-mode ticket only on the
// instance it was issued to, only for its fields, and vmmd opens the value
// through secretd only then.

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
)

type fakeConsumerOpener struct {
	values map[string]string // instance/consumer/name -> value
	asked  int
}

func (f *fakeConsumerOpener) OpenConsumerCredential(_ context.Context, instance, consumerID, name string) (string, error) {
	f.asked++
	v, ok := f.values[instance+"/"+consumerID+"/"+name]
	if !ok {
		return "", errors.New("secretd: refused")
	}
	return v, nil
}

func TestRuntimeConsumerCredentialRedeem(t *testing.T) {
	receiver := &runtimeConfigReceiver{ctx: context.Background(), log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	redeem := func(instance, ticket, name string) runtimeConfigResponse {
		return sendRuntimeConfigTestRequestForInstance(t, receiver, instance,
			runtimeConfigRequest{Kind: runtimeConsumerCredentialKind, Ticket: ticket, CredentialName: name})
	}
	if got := redeem("instance-1", "t", "sdk_key"); got.Error != "consumer_credentials_unavailable" {
		t.Fatalf("unarmed = %+v", got)
	}

	tickets := vmmdgrpc.NewConsumerCredentialTickets()
	opener := &fakeConsumerOpener{values: map[string]string{"instance-1/c-1/sdk_key": "sk_live_x"}}
	receiver.WithConsumerCredentials(tickets, opener)
	ticket, err := tickets.Issue("instance-1", "c-1", []string{"sdk_key", "other"})
	if err != nil {
		t.Fatal(err)
	}
	if got := redeem("instance-1", ticket, "sdk_key"); got.Error != "" || got.Credential == nil || *got.Credential != "sk_live_x" {
		t.Fatalf("redeem = %+v", got)
	}
	for name, c := range map[string]struct{ instance, ticket, field, want string }{
		"other instance":   {"instance-2", ticket, "sdk_key", "ticket_invalid"},
		"field not issued": {"instance-1", ticket, "github_token", "ticket_invalid"},
		"unknown ticket":   {"instance-1", "nope", "sdk_key", "ticket_invalid"},
		"secretd refuses":  {"instance-1", ticket, "other", "consumer_credential_unavailable"},
		"reserved name":    {"instance-1", ticket, "ticket", "invalid_request"},
	} {
		if got := redeem(c.instance, c.ticket, c.field); got.Error != c.want || got.Credential != nil {
			t.Errorf("%s = %+v, want %s", name, got, c.want)
		}
	}
	if opener.asked != 2 {
		t.Fatalf("secretd asked %d times; only valid redemptions may reach it", opener.asked)
	}
	// Ticket fields on any other kind are refused.
	if got := sendRuntimeConfigTestRequest(t, receiver, runtimeConfigRequest{Kind: "env", Ticket: ticket}); got.Error != "invalid_request" {
		t.Fatalf("ticket on env = %+v", got)
	}
}
