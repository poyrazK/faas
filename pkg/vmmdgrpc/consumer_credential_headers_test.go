package vmmdgrpc

// adr: 20261206150000 — vmmd opens header-mode consumer credentials under
// their fixed names, issues one ticket for fetch-mode fields, and fails
// closed on anything it cannot honour.

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
)

type fakeConsumerCredentialOpener struct {
	fakeEdgeHeaderOpener
	values map[string]string // consumer/name -> value
}

func (f *fakeConsumerCredentialOpener) OpenConsumerCredential(_ context.Context, _, consumerID, name string) (string, error) {
	v, ok := f.values[consumerID+"/"+name]
	if !ok {
		return "", errors.New("secretd: not found")
	}
	return v, nil
}

func consumerRef(name, consumer string) *vmmdpb.EdgeSecretHeader {
	return &vmmdpb.EdgeSecretHeader{Name: api.ConsumerCredentialHeaderName(name), Action: "set",
		SecretAppId: "app-a", ConsumerId: consumer, CredentialName: name}
}

func fetchRef(name, consumer string) *vmmdpb.EdgeSecretHeader {
	return &vmmdpb.EdgeSecretHeader{Name: api.CredentialTicketHeader, Action: consumerCredentialFetchAction,
		SecretAppId: "app-a", ConsumerId: consumer, CredentialName: name}
}

func TestOpenConsumerCredentialHeaders(t *testing.T) {
	ctx := context.Background()
	s := (&Server{log: slog.New(slog.NewTextHandler(io.Discard, nil))}).WithEdgeHeaderSecrets(
		&fakeConsumerCredentialOpener{values: map[string]string{"c-1/github_token": "ghp_x"}})

	got, err := s.openEdgeSecretHeaders(ctx, "i-1", []*vmmdpb.EdgeSecretHeader{consumerRef("github_token", "c-1")})
	if err != nil || len(got) != 1 || got[0].name != "Gregale-Credential-github-token" || got[0].value != "ghp_x" {
		t.Fatalf("header = %+v, %v", got, err)
	}
	if _, err := s.openEdgeSecretHeaders(ctx, "i-1", []*vmmdpb.EdgeSecretHeader{consumerRef("github_token", "c-2")}); status.Code(err) != codes.Unavailable {
		t.Fatalf("unknown value = %v, want Unavailable", err)
	}
	renamed := consumerRef("github_token", "c-1")
	renamed.Name = "Authorization"
	if _, err := s.openEdgeSecretHeaders(ctx, "i-1", []*vmmdpb.EdgeSecretHeader{renamed}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("renamed = %v, want InvalidArgument", err)
	}

	// Fetch fields need the ticket table.
	if _, err := s.openEdgeSecretHeaders(ctx, "i-1", []*vmmdpb.EdgeSecretHeader{fetchRef("sdk_key", "c-1")}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("fetch without tickets = %v, want FailedPrecondition", err)
	}
	tickets := NewConsumerCredentialTickets()
	s.WithConsumerCredentialTickets(tickets)
	got, err = s.openEdgeSecretHeaders(ctx, "i-1", []*vmmdpb.EdgeSecretHeader{
		consumerRef("github_token", "c-1"), fetchRef("sdk_key", "c-1"), fetchRef("other", "c-1")})
	if err != nil || len(got) != 2 || got[1].name != api.CredentialTicketHeader || !got[1].ticket || len(got[1].value) != 43 {
		t.Fatalf("fetch = %+v, %v", got, err)
	}
	ticket := got[1].value
	for _, name := range []string{"sdk_key", "other"} {
		if c, ok := tickets.Redeem("i-1", ticket, name); !ok || c != "c-1" {
			t.Fatalf("redeem %s = %q, %v", name, c, ok)
		}
	}
	if _, ok := tickets.Redeem("i-1", ticket, "github_token"); ok {
		t.Fatal("a ticket redeemed a field it was not issued for")
	}
	if _, ok := tickets.Redeem("i-2", ticket, "sdk_key"); ok {
		t.Fatal("a ticket redeemed on another instance")
	}

	for name, refs := range map[string][]*vmmdpb.EdgeSecretHeader{
		"two consumers":     {fetchRef("sdk_key", "c-1"), fetchRef("other", "c-2")},
		"fetch with header": {{Name: "Gregale-Credential-sdk-key", Action: "fetch", ConsumerId: "c-1", CredentialName: "sdk_key"}},
		"reserved name":     {fetchRef("ticket", "c-1")},
	} {
		if _, err := s.openEdgeSecretHeaders(ctx, "i-1", refs); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s = %v, want InvalidArgument", name, err)
		}
	}
}

func TestConsumerCredentialTicketLifetime(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tickets := NewConsumerCredentialTickets()
	tickets.now = func() time.Time { return now }
	ticket, err := tickets.issue("i-1", "c-1", []string{"sdk_key"})
	if err != nil {
		t.Fatal(err)
	}
	// In flight: live until the maximum life.
	now = now.Add(api.ConsumerCredentialTicketMaxLife - time.Second)
	if _, ok := tickets.Redeem("i-1", ticket, "sdk_key"); !ok {
		t.Fatal("in-flight ticket refused")
	}
	// The request ends: live for the TTL after.
	tickets.finish([]string{ticket})
	now = now.Add(api.ConsumerCredentialTicketTTL - time.Second)
	if _, ok := tickets.Redeem("i-1", ticket, "sdk_key"); !ok {
		t.Fatal("ticket refused inside the after-request window")
	}
	now = now.Add(2 * time.Second)
	if _, ok := tickets.Redeem("i-1", ticket, "sdk_key"); ok {
		t.Fatal("expired ticket redeemed")
	}
	if len(tickets.tickets) != 0 {
		t.Fatal("expired ticket kept")
	}
	if _, ok := tickets.Redeem("i-1", "", "sdk_key"); ok {
		t.Fatal("empty ticket redeemed")
	}

	// A request that outlives the maximum life ends with its ticket gone.
	long, _ := tickets.issue("i-1", "c-1", []string{"sdk_key"})
	now = now.Add(api.ConsumerCredentialTicketMaxLife + time.Second)
	tickets.finish([]string{long})
	if _, ok := tickets.Redeem("i-1", long, "sdk_key"); ok || len(tickets.tickets) != 0 {
		t.Fatal("a ticket past its maximum life came back")
	}
}
