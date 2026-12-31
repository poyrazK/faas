// adr: 20261231203032

package purchases_test

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/purchase"
	"github.com/onebox-faas/faas/pkg/state/purchases"
	"github.com/onebox-faas/faas/pkg/state/purchases/purchasestest"
)

var (
	account = uuid.MustParse("11111111-1111-1111-1111-111111111111")
	org     = uuid.MustParse("22222222-2222-2222-2222-222222222222")
	agent   = uuid.MustParse("33333333-3333-3333-3333-333333333333")
	agent2  = uuid.MustParse("44444444-4444-4444-4444-444444444444")
	tenant  = uuid.MustParse("55555555-5555-5555-5555-555555555555")
	tenant2 = uuid.MustParse("66666666-6666-6666-6666-666666666666")
	person  = uuid.MustParse("77777777-7777-7777-7777-777777777777")
	now     = time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
)

const network = "eip155:84532"

func some(id uuid.UUID) uuid.NullUUID { return uuid.NullUUID{UUID: id, Valid: true} }

type fixture struct {
	*testing.T
	*purchases.Store
	pool   *pgxpool.Pool
	wallet uuid.UUID
}

func open(t *testing.T) *fixture {
	t.Helper()
	pool := purchasestest.Open(t)
	if _, err := pool.Exec(t.Context(), fmt.Sprintf(`INSERT INTO accounts VALUES ('%s'); INSERT INTO orgs VALUES ('%s',true,'%s');
		INSERT INTO agents VALUES ('%s'),('%s'); INSERT INTO platform_tenants VALUES ('%s'),('%s');`, account, org, account, agent, agent2, tenant, tenant2)); err != nil {
		t.Fatal(err)
	}
	f := &fixture{T: t, Store: purchases.New(pool), pool: pool}
	f.wallet = f.connect(uuid.NullUUID{})
	return f
}

func (f *fixture) connect(of uuid.NullUUID) uuid.UUID {
	f.Helper()
	c, err := f.Connect(f.Context(), purchases.NewConnection{Account: account, Org: org, Tenant: of, Provider: "fake", Wallet: "0xwallet", Network: network})
	if err != nil {
		f.Fatal(err)
	}
	if err := f.SetConnectionState(f.Context(), org, c.ID, purchases.ConnectionActive); err != nil {
		f.Fatal(err)
	}
	return c.ID
}

func rule(edit func(*purchase.Policy)) purchase.Policy {
	p := purchase.Policy{MaxPerPurchase: 100, MaxPerDay: 1000, MaxPerMonth: 5000, AskAbove: 100, Sellers: []string{"api.example.com"}, ExpiresAt: now.AddDate(0, 0, 90)}
	if edit != nil {
		edit(&p)
	}
	return p
}

func (f *fixture) policy(scope purchases.Scope, edit func(*purchase.Policy)) {
	f.Helper()
	scope.Org = org
	if _, err := f.SetPolicy(f.Context(), account, scope, rule(edit), some(person), now); err != nil {
		f.Fatal(err)
	}
}

func (f *fixture) want(path string, price int64) purchases.Request {
	f.Helper()
	o, err := purchase.NewOffer("GET", "https://api.example.com/"+path, nil, "0xseller", network, "0xusdc", price)
	if err != nil {
		f.Fatal(err)
	}
	run := uuid.New()
	return purchases.Request{Account: account, Org: org, Agent: agent, Connection: f.wallet, Run: run, Lineage: run, Offer: o, Purpose: "test"}
}

func (f *fixture) ask(r purchases.Request, at time.Time, state purchase.State, reason string) purchases.Purchase {
	f.Helper()
	p, _, err := f.Request(f.Context(), r, at)
	if err != nil || p.State != string(state) || p.Reason != reason {
		f.Fatalf("request: %s %q, %v; want %s %q", p.State, p.Reason, err, state, reason)
	}
	return p
}

// signer stands in for a wallet provider and counts what it signs.
type signer struct{ signed atomic.Int64 }

func (s *signer) sign(p purchases.Purchase, at time.Time) purchases.Signed {
	n := s.signed.Add(1)
	return purchases.Signed{Sealed: []byte("sealed " + p.ID.String()), Nonce: fmt.Sprintf("%s-%d", p.ID, n), ValidUntil: at.Add(30 * time.Second)}
}

// total checks the organization's own day or month, and that every total
// matches the purchases it counts.
func (f *fixture) total(period string, reserved, spent int64) {
	f.Helper()
	var r, s int64
	if err := f.pool.QueryRow(f.Context(), `SELECT COALESCE(sum(t.reserved_microusd),0), COALESCE(sum(t.spent_microusd),0) FROM agent_purchase_totals t
		JOIN agent_purchase_policies p ON p.id=t.policy_id WHERE p.agent_id IS NULL AND p.platform_tenant_id IS NULL AND t.period=$1`, period).Scan(&r, &s); err != nil {
		f.Fatal(err)
	}
	if r != reserved || s != spent {
		f.Fatalf("%s holds %d and spent %d, want %d and %d", period, r, s, reserved, spent)
	}
	if d, err := f.Drift(f.Context(), 10); err != nil || len(d) != 0 {
		f.Fatalf("drift %+v, %v", d, err)
	}
}

func is(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("got %v, want %v", err, want)
	}
}

// buy takes a purchase as far as a stored signed payment.
func (f *fixture) buy(p purchases.Purchase, pay *signer) purchases.Purchase {
	f.Helper()
	if _, err := f.Reserve(f.Context(), p.ID, now); err != nil {
		f.Fatal(err)
	}
	out, err := f.RecordSigned(f.Context(), p.ID, pay.sign(p, now), now)
	if err != nil {
		f.Fatal(err)
	}
	return out
}

func (f *fixture) refused(err error, reason string) {
	f.Helper()
	var r *purchases.RefusedError
	if !errors.As(err, &r) || r.Reason != reason {
		f.Fatalf("got %v, want a refusal for %s", err, reason)
	}
}

func TestParallelRunsCannotPassALimit(t *testing.T) {
	f := open(t)
	f.policy(purchases.Scope{}, func(p *purchase.Policy) { p.MaxPerDay = 250 })
	// A second policy makes every reservation take several totals.
	f.policy(purchases.Scope{Agent: some(agent)}, nil)
	var ok, full atomic.Int64
	var wg sync.WaitGroup
	var pay signer
	for i := range 40 {
		wg.Go(func() {
			p, _, err := f.Request(t.Context(), f.want(fmt.Sprint(i), 10), now)
			if err != nil {
				t.Error(err)
				return
			}
			p, err = f.Reserve(t.Context(), p.ID, now)
			var refused *purchases.RefusedError
			if errors.As(err, &refused) && refused.Reason == purchase.ReasonDay {
				full.Add(1)
				return
			}
			if err != nil {
				t.Error(err)
				return
			}
			ok.Add(1)
			if _, err := f.RecordSigned(t.Context(), p.ID, pay.sign(p, now), now); err != nil {
				t.Error(err)
			}
			if i%2 == 0 {
				if _, err := f.RecordPaid(t.Context(), p.ID, "0xtx", true, now); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	if ok.Load() != 25 || full.Load() != 15 || pay.signed.Load() != 25 {
		t.Fatalf("%d reserved, %d refused, %d signed; want 25, 15 and 25", ok.Load(), full.Load(), pay.signed.Load())
	}
	var held int64
	if err := f.pool.QueryRow(t.Context(), `SELECT max(reserved_microusd+spent_microusd) FROM agent_purchase_totals WHERE period='day'`).Scan(&held); err != nil || held != 250 {
		t.Fatalf("the day holds %d, %v", held, err)
	}
	drift, err := f.Drift(t.Context(), 10)
	if err != nil || len(drift) != 0 {
		t.Fatalf("drift %+v, %v", drift, err)
	}
}

func TestOneLineOfRunsBuysOnce(t *testing.T) {
	f := open(t)
	f.policy(purchases.Scope{}, func(p *purchase.Policy) { p.MaxPerDay = 15 })
	first := f.want("report", 10)
	p := f.ask(first, now, purchase.Approved, "")
	var pay signer
	f.buy(p, &pay)

	// The run is rewound and asks again, at a new price.
	rewound := first
	rewound.Run, rewound.Offer.MicroUSD = uuid.New(), 12
	got, repeated, err := f.Request(t.Context(), rewound, now)
	if err != nil || !repeated || got.ID != p.ID || got.State != string(purchase.Signed) || got.PriceMicrousd != 10 {
		t.Fatalf("a rewound run got %+v, %v, %v", got, repeated, err)
	}
	if _, err := f.RecordPaid(t.Context(), p.ID, "0xtx", true, now); err != nil {
		t.Fatal(err)
	}
	if got, repeated, err = f.Request(t.Context(), rewound, now); err != nil || !repeated || got.State != string(purchase.Paid) {
		t.Fatalf("after it was paid: %+v, %v, %v", got, repeated, err)
	}

	// Again asks a person, and the total still counts the first one.
	again := rewound
	again.Circumstances.Again = true
	q := f.ask(again, now, purchase.Awaiting, purchase.ReasonAgain)
	if q.ID == p.ID {
		t.Fatal("again returned the first purchase")
	}
	if _, err := f.Answer(t.Context(), org, q.ID, person, true, now); err != nil {
		t.Fatal(err)
	}
	_, err = f.Reserve(t.Context(), q.ID, now)
	f.refused(err, purchase.ReasonDay)
	f.total("day", 0, 10)
	f.total("month", 0, 10)
	if pay.signed.Load() != 1 {
		t.Fatalf("%d payments were signed", pay.signed.Load())
	}

	// Another line of runs may buy it, and again without a first time is an
	// ordinary purchase.
	other := f.want("report", 5)
	other.Circumstances.Again = true
	f.ask(other, now, purchase.Approved, "")
}

func TestParallelRequestsMakeOnePurchase(t *testing.T) {
	f := open(t)
	f.policy(purchases.Scope{}, nil)
	r := f.want("same", 10)
	var ids sync.Map
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			p, _, err := f.Request(t.Context(), r, now)
			if err != nil {
				t.Error(err)
			}
			ids.Store(p.ID, true)
			if _, err := f.Reserve(t.Context(), p.ID, now); err != nil && !errors.Is(err, purchases.ErrState) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	n := 0
	ids.Range(func(any, any) bool { n++; return true })
	if n != 1 {
		t.Fatalf("%d purchases", n)
	}
	f.total("day", 10, 0)
}

// The process dies after each step in turn. Whatever happens, the wallet
// signs at most once and money that may have moved stays counted.
func TestCrashAtEveryStep(t *testing.T) {
	for _, c := range []struct {
		after          string
		signed         int64
		state          purchase.State
		reserved, paid int64
	}{
		{"request", 0, purchase.Expired, 0, 0},
		{"reserve", 0, purchase.NotPaid, 0, 0},
		// The provider answered, but nothing was stored, so nothing was sent.
		{"sign", 1, purchase.NotPaid, 0, 0},
		{"store", 1, purchase.Unknown, 10, 0},
		{"settle", 1, purchase.Paid, 0, 10},
	} {
		t.Run(c.after, func(t *testing.T) {
			f := open(t)
			f.policy(purchases.Scope{}, nil)
			var pay signer
			p := f.ask(f.want("a", 10), now, purchase.Approved, "")
			var sig purchases.Signed
			for _, step := range []struct {
				name string
				run  func() error
			}{
				{"request", func() error { return nil }},
				{"reserve", func() error { _, err := f.Reserve(t.Context(), p.ID, now); return err }},
				{"sign", func() error { sig = pay.sign(p, now); return nil }},
				{"store", func() error { _, err := f.RecordSigned(t.Context(), p.ID, sig, now); return err }},
				{"settle", func() error { _, err := f.RecordPaid(t.Context(), p.ID, "0xtx", true, now); return err }},
			} {
				if err := step.run(); err != nil {
					t.Fatalf("%s: %v", step.name, err)
				}
				if step.name == c.after {
					break
				}
			}
			later := now.Add(api.AgentPurchaseReserveWait)
			for range 2 {
				if _, err := f.Sweep(t.Context(), later, 10); err != nil {
					t.Fatal(err)
				}
			}
			got, err := f.Purchase(t.Context(), org, p.ID)
			if err != nil || got.State != string(c.state) || pay.signed.Load() != c.signed {
				t.Fatalf("state %s, %d signed, %v", got.State, pay.signed.Load(), err)
			}
			f.total("day", c.reserved, c.paid)
			if c.after == "sign" {
				// The process was only slow. It must learn not to send.
				_, err := f.RecordSigned(t.Context(), p.ID, sig, now)
				is(t, err, purchases.ErrState)
			}
		})
	}
}

func TestUnknownPaymentsStayCounted(t *testing.T) {
	f := open(t)
	f.policy(purchases.Scope{}, func(p *purchase.Policy) { p.MaxPerDay = 20 })
	var pay signer
	settled := f.buy(f.ask(f.want("a", 10), now, purchase.Approved, ""), &pay)
	lost := f.buy(f.ask(f.want("b", 10), now, purchase.Approved, ""), &pay)
	if string(lost.SignedPayment) == "" {
		t.Fatal("the signed payment was not kept")
	}
	// The seller says no, but it can still settle what it holds.
	_, err := f.RecordNotPaid(t.Context(), lost.ID, now)
	is(t, err, purchases.ErrStillPayable)
	expired := now.Add(31 * time.Second)
	if n, err := f.Sweep(t.Context(), expired, 10); err != nil || n != 2 {
		t.Fatalf("swept %d, %v", n, err)
	}
	f.total("day", 20, 0)
	third := f.ask(f.want("c", 1), now, purchase.Approved, "")
	_, err = f.Reserve(t.Context(), third.ID, now)
	f.refused(err, purchase.ReasonDay)

	got, err := f.RecordPaid(t.Context(), settled.ID, "0xtx", false, expired)
	if err != nil || got.State != string(purchase.Paid) || got.Delivered.Bool || !got.Delivered.Valid || got.SignedPayment != nil {
		t.Fatalf("found paid: %+v, %v", got, err)
	}
	for range 2 { // the second changes nothing
		if got, err = f.RecordNotPaid(t.Context(), lost.ID, expired); err != nil || got.State != string(purchase.NotPaid) || got.SignedPayment != nil {
			t.Fatalf("found not paid: %+v, %v", got, err)
		}
	}
	_, err = f.RecordPaid(t.Context(), lost.ID, "0xtx", true, expired)
	is(t, err, purchases.ErrState)
	f.total("day", 0, 10)
	f.total("month", 0, 10)
}

func TestTotalsOutliveThePolicy(t *testing.T) {
	f := open(t)
	f.policy(purchases.Scope{}, func(p *purchase.Policy) { p.MaxPerDay = 10 })
	p := f.ask(f.want("a", 10), now, purchase.Approved, "")
	if _, err := f.Reserve(t.Context(), p.ID, now); err != nil {
		t.Fatal(err)
	}
	if err := f.ClearPolicy(t.Context(), purchases.Scope{Org: org}); err != nil {
		t.Fatal(err)
	}
	f.ask(f.want("b", 1), now, purchase.Refused, purchase.ReasonNoPolicy)
	f.policy(purchases.Scope{}, func(p *purchase.Policy) { p.MaxPerDay = 10 })
	q := f.ask(f.want("c", 1), now, purchase.Approved, "")
	_, err := f.Reserve(t.Context(), q.ID, now)
	f.refused(err, purchase.ReasonDay)

	// The next day and month start at zero, and what the old ones hold stays there.
	tomorrow := now.AddDate(0, 0, 1)
	r := f.ask(f.want("d", 7), tomorrow, purchase.Approved, "")
	if _, err := f.Reserve(t.Context(), r.ID, tomorrow); err != nil {
		t.Fatal(err)
	}
	f.total("day", 17, 0)
	f.total("month", 17, 0)
}

func TestEveryPolicyHasToAgree(t *testing.T) {
	f := open(t)
	// A narrower policy cannot stand alone.
	f.policy(purchases.Scope{Agent: some(agent)}, func(p *purchase.Policy) { p.MaxPerDay, p.MaxPerMonth = 5, 0 })
	f.ask(f.want("a", 1), now, purchase.Refused, purchase.ReasonNoPolicy)
	f.policy(purchases.Scope{}, nil)
	p := f.ask(f.want("b", 6), now, purchase.Approved, "")
	_, err := f.Reserve(t.Context(), p.ID, now)
	f.refused(err, purchase.ReasonDay)
	// The organization's totals were counted first, and undone.
	f.total("day", 0, 0)
	f.total("month", 0, 0)
	r := f.want("c", 6)
	r.Agent = agent2
	q := f.ask(r, now, purchase.Approved, "")
	if _, err := f.Reserve(t.Context(), q.ID, now); err != nil {
		t.Fatalf("another agent: %v", err)
	}
	f.total("day", 6, 0)

	f.policy(purchases.Scope{Tenant: some(tenant)}, func(p *purchase.Policy) { p.MaxPerPurchase, p.AskAbove = 2, 2 })
	r = f.want("d", 3)
	r.Agent, r.Tenant = agent2, some(tenant)
	f.ask(r, now, purchase.Refused, purchase.ReasonPrice)
	r.Tenant = some(tenant2)
	f.ask(r, now, purchase.Approved, "")
}

func TestApprovalCoversOneOffer(t *testing.T) {
	f := open(t)
	f.policy(purchases.Scope{}, func(p *purchase.Policy) { p.AskAbove = 0 })
	r := f.want("a", 10)
	p := f.ask(r, now, purchase.Awaiting, purchase.ReasonAskAbove)
	_, err := f.Reserve(t.Context(), p.ID, now)
	is(t, err, purchases.ErrState)
	_, err = f.Answer(t.Context(), uuid.New(), p.ID, person, true, now)
	is(t, err, purchases.ErrNotFound)
	if _, err := f.Answer(t.Context(), org, p.ID, person, true, now); err != nil {
		t.Fatal(err)
	}
	if got := f.ask(r, now, purchase.Approved, purchase.ReasonAskAbove); got.ID != p.ID {
		t.Fatal("the approved purchase was not found")
	}
	for name, change := range map[string]func(*purchases.Request){
		"price":           func(r *purchases.Request) { r.Offer.MicroUSD++ },
		"recipient":       func(r *purchases.Request) { r.Offer.Recipient = "0xthief" },
		"outside content": func(r *purchases.Request) { r.Circumstances.OutsideContent = true },
	} {
		change(&r)
		if got := f.ask(r, now, purchase.Awaiting, purchase.ReasonAskAbove); got.ID != p.ID || got.DecidedBy.Valid {
			t.Fatalf("%s: %+v", name, got)
		}
		if _, err := f.Answer(t.Context(), org, p.ID, person, true, now); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	// A person's yes passes a question, not a limit set since.
	f.policy(purchases.Scope{}, func(p *purchase.Policy) { p.MaxPerPurchase, p.AskAbove = 5, 0 })
	_, err = f.Reserve(t.Context(), p.ID, now)
	f.refused(err, purchase.ReasonPrice)

	q := f.ask(f.want("b", 5), now, purchase.Awaiting, purchase.ReasonAskAbove)
	if got, err := f.Answer(t.Context(), org, q.ID, person, false, now); err != nil || got.State != string(purchase.Denied) {
		t.Fatalf("denied: %+v, %v", got, err)
	}
	late := f.ask(f.want("c", 5), now, purchase.Awaiting, purchase.ReasonAskAbove)
	_, err = f.Answer(t.Context(), org, late.ID, person, true, now.Add(api.AgentPurchaseApprovalWait))
	is(t, err, purchases.ErrState)
}

func TestAStricterPolicyAsksBeforeReserving(t *testing.T) {
	f := open(t)
	f.policy(purchases.Scope{}, nil)
	p := f.ask(f.want("a", 10), now, purchase.Approved, "")
	f.policy(purchases.Scope{}, func(p *purchase.Policy) { p.AskAbove = 9 })
	_, err := f.Reserve(t.Context(), p.ID, now)
	is(t, err, purchases.ErrApproval)
	if got, err := f.Purchase(t.Context(), org, p.ID); err != nil || got.State != string(purchase.Awaiting) {
		t.Fatalf("%+v, %v", got, err)
	}
	f.total("day", 0, 0)
}

func TestWalletsPayOnlyForTheirOwner(t *testing.T) {
	f := open(t)
	f.policy(purchases.Scope{}, nil)
	theirs := f.connect(some(tenant))
	for name, c := range map[string]struct {
		wallet uuid.UUID
		tenant uuid.NullUUID
		want   error
	}{
		"the account's, for itself":         {f.wallet, uuid.NullUUID{}, nil},
		"the account's, for a customer":     {f.wallet, some(tenant), nil},
		"a customer's, for them":            {theirs, some(tenant), nil},
		"a customer's, for another":         {theirs, some(tenant2), purchases.ErrConnection},
		"a customer's, for the account":     {theirs, uuid.NullUUID{}, purchases.ErrConnection},
		"a wallet that does not exist here": {uuid.New(), uuid.NullUUID{}, purchases.ErrConnection},
	} {
		r := f.want("a", 1)
		r.Connection, r.Tenant = c.wallet, c.tenant
		if _, _, err := f.Request(t.Context(), r, now); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	r := f.want("b", 1)
	r.Offer.Network = "eip155:8453"
	_, _, err := f.Request(t.Context(), r, now)
	is(t, err, purchases.ErrConnection)

	// A pause stops what was approved but not reserved.
	p := f.ask(f.want("c", 1), now, purchase.Approved, "")
	if err := f.SetConnectionState(t.Context(), org, f.wallet, purchases.ConnectionPaused); err != nil {
		t.Fatal(err)
	}
	_, err = f.Reserve(t.Context(), p.ID, now)
	is(t, err, purchases.ErrConnection)
	f.total("day", 0, 0)
	if err := f.SetConnectionState(t.Context(), org, f.wallet, purchases.ConnectionRemoved); err != nil {
		t.Fatal(err)
	}
	is(t, f.SetConnectionState(t.Context(), org, f.wallet, purchases.ConnectionActive), purchases.ErrNotFound)
}

// A run buys for its app's organization, under the first run of its line, and
// a test or development run sees no wallet with real money.
func TestBuyer(t *testing.T) {
	f := open(t)
	f.policy(purchases.Scope{}, nil)
	first, again, fanned, candidate := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	shared, sharedAgent, app := uuid.New(), uuid.New(), uuid.New()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := f.pool.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	run := func(id, agent uuid.UUID, tenant uuid.NullUUID, trigger string) {
		t.Helper()
		exec(`INSERT INTO agent_runs (id,account_id,agent_id,tenant_id,trigger,lease_token) VALUES ($1,$2,$3,$4,$5,'lease')`, id, account, agent, tenant, trigger)
	}
	run(candidate, agent, some(tenant), "api")
	exec(`INSERT INTO agent_run_fanout_members VALUES ($1,$2)`, candidate, fanned)
	exec(`INSERT INTO agent_run_continuations VALUES ($1,$2),($3,$4)`, fanned, again, again, first)
	theirs := f.connect(some(tenant))
	f.connect(some(tenant2))
	b, err := f.Buyer(t.Context(), account, candidate, "lease")
	if err != nil || b.Org != org || b.Agent != agent || b.Lineage != first || b.Tenant != some(tenant) || b.OutsideContent || b.TestOnly || len(b.Policies) != 1 {
		t.Fatalf("buyer %+v, %v", b, err)
	}
	if len(b.Wallets) != 2 || b.Wallets[0].ID != theirs || b.Wallets[1].ID != f.wallet {
		t.Fatalf("wallets %+v, want the tenant's, then the owner's", b.Wallets)
	}
	exec(`INSERT INTO agent_run_capability_summaries VALUES ($1,'web_fetch')`, candidate)
	if b, err = f.Buyer(t.Context(), account, candidate, "lease"); err != nil || !b.OutsideContent {
		t.Fatalf("after outside content: %+v, %v", b, err)
	}

	live, err := f.Connect(t.Context(), purchases.NewConnection{Account: account, Org: org, Provider: "privy", Wallet: "0xlive", Network: "eip155:8453", Livemode: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.SetConnectionState(t.Context(), org, live.ID, purchases.ConnectionActive); err != nil {
		t.Fatal(err)
	}
	for trigger, wallets := range map[string]int{"api": 2, "test": 1, "dev": 1} {
		id := uuid.New()
		run(id, agent, uuid.NullUUID{}, trigger)
		if b, err := f.Buyer(t.Context(), account, id, "lease"); err != nil || len(b.Wallets) != wallets || b.Lineage != id {
			t.Fatalf("%s run: %d wallets, %v", trigger, len(b.Wallets), err)
		}
	}

	exec(`INSERT INTO orgs VALUES ($1)`, shared)
	exec(`INSERT INTO apps VALUES ($1,$2)`, app, shared)
	exec(`INSERT INTO agents VALUES ($1,$2)`, sharedAgent, app)
	inShared := uuid.New()
	run(inShared, sharedAgent, uuid.NullUUID{}, "api")
	if b, err := f.Buyer(t.Context(), account, inShared, "lease"); err != nil || b.Org != shared || len(b.Policies) != 0 || len(b.Wallets) != 0 {
		t.Fatalf("a shared organization's run: %+v, %v", b, err)
	}

	_, err = f.Buyer(t.Context(), account, candidate, "old lease")
	is(t, err, purchases.ErrNotFound)
	exec(`UPDATE agent_runs SET cancel_requested_at=now() WHERE id=$1`, candidate)
	_, err = f.Buyer(t.Context(), account, candidate, "lease")
	is(t, err, purchases.ErrNotFound)
}

func TestReleaseOnlyBeforeAPaymentIsStored(t *testing.T) {
	f := open(t)
	f.policy(purchases.Scope{}, nil)
	p := f.ask(f.want("a", 10), now, purchase.Approved, "")
	if _, err := f.Reserve(t.Context(), p.ID, now); err != nil {
		t.Fatal(err)
	}
	if out, err := f.Release(t.Context(), p.ID, now); err != nil || out.State != string(purchase.NotPaid) {
		t.Fatalf("release: %s, %v", out.State, err)
	}
	f.total("day", 0, 0)
	q := f.ask(f.want("b", 10), now, purchase.Approved, "")
	f.buy(q, &signer{})
	_, err := f.Release(t.Context(), q.ID, now)
	is(t, err, purchases.ErrState)
	f.total("day", 10, 0)
}
