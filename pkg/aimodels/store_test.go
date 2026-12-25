package aimodels_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/aimodels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

func openStore(t *testing.T, plan api.Plan) (*aimodels.Store, string) {
	t.Helper()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(context.Background(), pool); err != nil {
		t.Fatal(err)
	}
	account, err := state.NewPgStore(pool).CreateAccount(context.Background(), "models-"+uuid.NewString()+"@example.com", plan)
	if err != nil {
		t.Fatal(err)
	}
	return aimodels.New(pool), account.ID
}

func credit(t *testing.T, s *aimodels.Store, account string) int64 {
	t.Helper()
	b, err := s.Balance(context.Background(), account)
	if err != nil {
		t.Fatal(err)
	}
	return b.CreditMillicents
}

func TestPurchaseAndRefund(t *testing.T) {
	s, account := openStore(t, api.PlanPro)
	ctx := context.Background()
	for range 2 { // a redelivered webhook credits once
		if err := s.Purchase(ctx, account, "polar", "order-1", 1_000_000, 1200); err != nil {
			t.Fatal(err)
		}
	}
	if got := credit(t, s, account); got != 1_000_000 {
		t.Fatalf("credit = %d", got)
	}
	for _, step := range []struct {
		refund string
		cents  int64
		want   int64
	}{
		{"r1", 600, 500_000}, // half of the taxed total is half of the credit
		{"r1", 600, 500_000}, // a replay changes nothing
		{"r2", 900, 0},       // never more than the pack
		{"r3", 100, 0},
	} {
		known, err := s.Refund(ctx, "polar", "order-1", step.refund, step.cents)
		if err != nil || !known || credit(t, s, account) != step.want {
			t.Fatalf("refund %s: known=%t err=%v credit=%d want %d", step.refund, known, err, credit(t, s, account), step.want)
		}
	}
	if known, err := s.Refund(ctx, "polar", "subscription-order", "r9", 100); err != nil || known {
		t.Fatalf("unrelated refund: %t %v", known, err)
	}
	if err := s.Purchase(ctx, uuid.NewString(), "polar", "order-2", 1000, 1); !errors.Is(err, aimodels.ErrConflict) {
		t.Fatalf("purchase for a missing account = %v", err)
	}
	entries, err := s.Entries(ctx, account, 10)
	if err != nil || len(entries) != 3 {
		t.Fatalf("entries = %+v, %v", entries, err)
	}
}

func TestSupplierNeedsApprovalAndKey(t *testing.T) {
	s, _ := openStore(t, api.PlanPro)
	ctx := context.Background()
	base := aimodels.SupplierUpdate{Name: "host-" + uuid.NewString()[:8], Origin: "https://api.host.test", DailyCostLimitMillicents: 1000, Enabled: true}
	noApproval, noKey := base, base
	noApproval.SealedKey, noKey.ResaleApproval = []byte("k"), "contract"
	for name, update := range map[string]aimodels.SupplierUpdate{"no approval": noApproval, "no key": noKey} {
		if err := s.PutSupplier(ctx, update); !errors.Is(err, aimodels.ErrInvalid) {
			t.Errorf("%s = %v", name, err)
		}
	}
	good := noKey
	good.SealedKey = []byte("k")
	if err := s.PutSupplier(ctx, good); err != nil {
		t.Fatal(err)
	}
	good.SealedKey = nil
	if err := s.PutSupplier(ctx, good); err != nil {
		t.Fatalf("keeping the key = %v", err)
	}
	good.Origin = "https://other.host.test"
	if err := s.PutSupplier(ctx, good); !errors.Is(err, aimodels.ErrConflict) {
		t.Fatalf("the stored key would go to another host: %v", err)
	}
}

func TestConnectNeedsAPaidPlan(t *testing.T) {
	s, account := openStore(t, api.PlanFree)
	if _, err := s.Connect(context.Background(), account, 10); err == nil {
		t.Fatal("a Free account connected")
	}
}

// A seal-domain key rotation must reach supplier keys too.
func TestSupplierKeyIsResealed(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	old, renewed := []byte("old-"+uuid.NewString()), []byte("new-"+uuid.NewString())
	if err := aimodels.New(pool).PutSupplier(ctx, aimodels.SupplierUpdate{Name: "host-" + uuid.NewString()[:8],
		Origin: "https://api.host.test", DailyCostLimitMillicents: 1000, SealedKey: old}); err != nil {
		t.Fatal(err)
	}
	st := state.NewPgStore(pool)
	reseal := func() bool {
		rows, err := st.ListOutboundSealedCredentials(ctx, "primary", "zz", 1000)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.Kind == state.OutboundSealedCredentialSupplier && string(row.Sealed) == string(old) {
				if ok, err := st.ResealOutboundCredential(ctx, row, renewed); err != nil || !ok {
					t.Fatalf("reseal = %t, %v", ok, err)
				}
				return true
			}
		}
		return false
	}
	if !reseal() {
		t.Fatal("the supplier key is not listed for resealing")
	}
	if reseal() {
		t.Fatal("the old ciphertext is still stored")
	}
}

// Providers do not deliver events in order.
func TestRefundBeforePurchase(t *testing.T) {
	s, account := openStore(t, api.PlanPro)
	ctx := context.Background()
	for range 2 {
		if known, err := s.Refund(ctx, "polar", "order-1", "r1", 600); err != nil || known {
			t.Fatalf("early refund: %t %v", known, err)
		}
	}
	for range 2 {
		if err := s.Purchase(ctx, account, "polar", "order-1", 1_000_000, 1200); err != nil {
			t.Fatal(err)
		}
		if got := credit(t, s, account); got != 500_000 {
			t.Fatalf("credit = %d, want the refunded half gone", got)
		}
	}
	if known, err := s.Refund(ctx, "polar", "order-1", "r1", 600); err != nil || !known || credit(t, s, account) != 500_000 {
		t.Fatalf("redelivered refund: %t %v", known, err)
	}
}

func TestGrantReportsARepeat(t *testing.T) {
	s, account := openStore(t, api.PlanPro)
	_, other := openStore(t, api.PlanPro)
	ctx := context.Background()
	for _, want := range []bool{true, false} {
		if added, err := s.Grant(ctx, account, "g1", 1000, "pilot"); err != nil || added != want {
			t.Fatalf("grant = %t %v, want %t", added, err, want)
		}
	}
	for _, reuse := range []struct {
		account string
		amount  int64
	}{{account, 2000}, {other, 1000}} {
		if _, err := s.Grant(ctx, reuse.account, "g1", reuse.amount, "pilot"); !errors.Is(err, aimodels.ErrConflict) {
			t.Fatalf("key reused for %+v = %v", reuse, err)
		}
	}
	if got := credit(t, s, account); got != 1000 {
		t.Fatalf("credit = %d", got)
	}
}

// The gateway serves the Gregale integration only as an OpenAI-format one,
// and its models have no moderation endpoint.
func TestGregaleIntegrationKeepsItsFormat(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	pg, mem := state.NewPgStore(pool), state.NewMemStore()
	account, err := pg.CreateAccount(ctx, "models-"+uuid.NewString()+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	id, err := aimodels.New(pool).Connect(ctx, account.ID, state.MaxCustomerOutboundIntegrations)
	if err != nil {
		t.Fatal(err)
	}
	mem.SeedOutboundIntegrationOffer(state.OutboundIntegrationOffer{ID: id, AccountID: account.ID, Name: "gregale", OwnerKind: "customer",
		CredentialSource: "gregale", Enabled: true, AIProvider: api.OutboundAIProviderOpenAI})
	for name, store := range map[string]interface {
		state.OutboundAIStore
		state.OutboundAIContentPolicyStore
	}{"postgres": pg, "memory": mem} {
		for _, provider := range []string{"", api.OutboundAIProviderAnthropic} {
			if err := store.SetOutboundAIPolicy(ctx, account.ID, id, state.OutboundAIPolicy{Provider: provider}); !errors.Is(err, state.ErrInvalidArgument) {
				t.Errorf("%s: provider %q = %v", name, provider, err)
			}
		}
		if err := store.SetOutboundAIPolicy(ctx, account.ID, uuid.NewString(), state.OutboundAIPolicy{}); !errors.Is(err, state.ErrNotFound) {
			t.Errorf("%s: missing integration = %v", name, err)
		}
		limit := int64(1000)
		if err := store.SetOutboundAIPolicy(ctx, account.ID, id, state.OutboundAIPolicy{Provider: api.OutboundAIProviderOpenAI, DailyCostLimit: &limit}); err != nil {
			t.Errorf("%s: ordinary policy = %v", name, err)
		}
		moderation := api.OutboundAIModeration{Action: "block", Kind: api.OutboundAIModerationKindOpenAI, IntegrationID: id, Categories: []string{"hate"}, OnError: "block"}
		if err := store.SetOutboundAIContentPolicy(ctx, account.ID, id, api.OutboundAIContentPolicy{Moderation: moderation}); !errors.Is(err, state.ErrInvalidArgument) {
			t.Errorf("%s: openai_moderation = %v", name, err)
		}
		moderation.Kind, moderation.Model = api.OutboundAIModerationKindClassifier, "open-chat"
		if err := store.SetOutboundAIContentPolicy(ctx, account.ID, id, api.OutboundAIContentPolicy{Moderation: moderation}); err != nil {
			t.Errorf("%s: classifier = %v", name, err)
		}
	}
}
