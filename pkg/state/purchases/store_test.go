// adr: 20261231203032

package purchases_test

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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

// link opens a run approval about the purchase.
func (f *fixture) link(p purchases.Purchase) uuid.UUID {
	f.Helper()
	approval := purchasestest.Approval(f.T, f.pool, account, p.RunID, time.Now().Add(time.Hour))
	if err := f.LinkApproval(f.Context(), p, approval, now.Add(time.Hour), now); err != nil {
		f.Fatal(err)
	}
	return approval
}

// answer asks a person about the purchase and applies what they say.
func (f *fixture) answer(p purchases.Purchase, decision string, want purchase.State) {
	f.Helper()
	purchasestest.Decide(f.T, f.pool, f.link(p), person, decision)
	got, open, err := f.ApplyAnswer(f.Context(), p.ID, now)
	if err != nil || open || got.State != string(want) || got.DecidedBy.UUID != person {
		f.Fatalf("answer %s: %+v, %v, %v", decision, got, open, err)
	}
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
	f.answer(q, "approve", purchase.Approved)
	// A retry goes on with the second purchase instead of asking once more.
	if got := f.ask(again, now, purchase.Approved, purchase.ReasonAgain); got.ID != q.ID {
		t.Fatal("a retry asked for a third purchase")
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
	f.answer(p, "approve", purchase.Approved)
	if got := f.ask(r, now, purchase.Approved, purchase.ReasonAskAbove); got.ID != p.ID {
		t.Fatal("the approved purchase was not found")
	}
	for name, change := range map[string]func(*purchases.Request){
		"price":           func(r *purchases.Request) { r.Offer.MicroUSD++ },
		"recipient":       func(r *purchases.Request) { r.Offer.Recipient = "0xthief" },
		"outside content": func(r *purchases.Request) { r.Circumstances.OutsideContent = true },
	} {
		change(&r)
		if got := f.ask(r, now, purchase.Awaiting, purchase.ReasonAskAbove); got.ID != p.ID || got.DecidedBy.Valid || got.ApprovalID.Valid {
			t.Fatalf("%s: %+v", name, got)
		} else {
			f.answer(got, "approve", purchase.Approved)
		}
	}
	// A person's yes passes a question, not a limit set since.
	f.policy(purchases.Scope{}, func(p *purchase.Policy) { p.MaxPerPurchase, p.AskAbove = 5, 0 })
	_, err = f.Reserve(t.Context(), p.ID, now)
	f.refused(err, purchase.ReasonPrice)

}

// What a person denied is not asked for again in that line of runs, at any
// price, and not as a second purchase either.
func TestDeniedStaysDenied(t *testing.T) {
	f := open(t)
	f.policy(purchases.Scope{}, func(p *purchase.Policy) { p.AskAbove = 0 })
	r := f.want("b", 5)
	p := f.ask(r, now, purchase.Awaiting, purchase.ReasonAskAbove)
	f.answer(p, "deny", purchase.Denied)
	r.Run = uuid.New()
	for name, change := range map[string]func(*purchases.Request){"same": func(*purchases.Request) {},
		"cheaper": func(r *purchases.Request) { r.Offer.MicroUSD = 1 }, "again": func(r *purchases.Request) { r.Circumstances.Again = true }} {
		q := r
		change(&q)
		if got, repeated, err := f.Request(t.Context(), q, now); err != nil || !repeated || got.ID != p.ID || got.State != string(purchase.Denied) {
			t.Fatalf("%s: %+v, %v, %v", name, got, repeated, err)
		}
	}
	f.ask(f.want("b", 5), now, purchase.Awaiting, purchase.ReasonAskAbove) // another line
}

// The call that asked may be gone when the person answers.
func TestSweepKeepsAPersonsNo(t *testing.T) {
	f := open(t)
	f.policy(purchases.Scope{}, func(p *purchase.Policy) { p.AskAbove = 0 })
	denied, silent := f.want("a", 5), f.want("b", 5)
	for _, r := range []purchases.Request{denied, silent} {
		p := f.ask(r, now, purchase.Awaiting, purchase.ReasonAskAbove)
		approval := f.link(p)
		if r.Run == denied.Run {
			purchasestest.Decide(t, f.pool, approval, person, "deny")
		}
	}
	later := now.Add(2 * time.Hour)
	if n, err := f.Sweep(t.Context(), later, 10); err != nil || n != 2 {
		t.Fatalf("swept %d, %v", n, err)
	}
	if got, _, err := f.Request(t.Context(), denied, later); err != nil || got.State != string(purchase.Denied) || got.DecidedBy.UUID != person {
		t.Fatalf("denied: %+v, %v", got, err)
	}
	f.ask(silent, later, purchase.Awaiting, purchase.ReasonAskAbove)
}

func TestAnApprovalIsForTheTermsItShowed(t *testing.T) {
	f := open(t)
	f.policy(purchases.Scope{}, func(p *purchase.Policy) { p.AskAbove = 0 })
	r := f.want("a", 5)
	p := f.ask(r, now, purchase.Awaiting, purchase.ReasonAskAbove)
	if got, open, err := f.ApplyAnswer(t.Context(), p.ID, now); err != nil || open || got.State != string(purchase.Awaiting) {
		t.Fatalf("before anyone was asked: %+v, %v, %v", got, open, err)
	}
	r.Offer.MicroUSD = 6
	f.ask(r, now.Add(time.Second), purchase.Awaiting, purchase.ReasonAskAbove)
	until := time.Now().Add(time.Hour)
	is(t, f.LinkApproval(t.Context(), p, purchasestest.Approval(t, f.pool, account, p.RunID, until), until, now), purchases.ErrState)

	// While a call waits, another learns that the question is open. Once it
	// stops waiting, somebody has to ask anew.
	q := f.ask(r, now, purchase.Awaiting, purchase.ReasonAskAbove)
	approval := f.link(q)
	if _, open, err := f.ApplyAnswer(t.Context(), q.ID, now); err != nil || !open {
		t.Fatalf("open %v, %v", open, err)
	}
	if _, err := f.pool.Exec(t.Context(), `UPDATE agent_run_approvals SET released_at=now() WHERE id=$1`, approval); err != nil {
		t.Fatal(err)
	}
	if _, open, err := f.ApplyAnswer(t.Context(), q.ID, now); err != nil || open {
		t.Fatalf("released: open %v, %v", open, err)
	}
}

// An agent version that asks about every purchase is not answered by what a
// policy alone allowed before.
func TestTheVersionCanAskAboutEveryPurchase(t *testing.T) {
	f := open(t)
	f.policy(purchases.Scope{}, nil)
	r := f.want("a", 5)
	p := f.ask(r, now, purchase.Approved, "")
	r.Circumstances.Approve = true
	q := f.ask(r, now, purchase.Awaiting, purchase.ReasonAgentPolicy)
	if q.ID != p.ID {
		t.Fatal("it made a second purchase")
	}
	f.answer(q, "approve", purchase.Approved)
	f.ask(r, now, purchase.Approved, purchase.ReasonAgentPolicy)
	if _, err := f.Reserve(t.Context(), q.ID, now); err != nil {
		t.Fatal(err)
	}
	// An approval that nobody used in time is asked for again.
	late := f.want("b", 5)
	late.Circumstances.Approve = true
	f.answer(f.ask(late, now, purchase.Awaiting, purchase.ReasonAgentPolicy), "approve", purchase.Approved)
	f.ask(late, now.Add(time.Hour), purchase.Awaiting, purchase.ReasonAgentPolicy)
}

func TestWebhooksTellWhatBecameOfAPurchase(t *testing.T) {
	f := open(t)
	f.policy(purchases.Scope{}, nil)
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO app_webhooks (account_id,event_filter) VALUES ($1,'{agent_purchase.paid,agent_purchase.refused,agent_purchase.unknown,agent_purchase.not_paid}'),($1,'{agent_run.finished}')`, account); err != nil {
		t.Fatal(err)
	}
	var pay signer
	f.ask(f.want("dear", 101), now, purchase.Refused, purchase.ReasonPrice)
	paid, lost := f.ask(f.want("a", 5), now, purchase.Approved, ""), f.ask(f.want("b", 5), now, purchase.Approved, "")
	f.buy(paid, &pay)
	f.buy(lost, &pay)
	for range 2 { // a second report is not a second event
		if _, err := f.RecordPaid(t.Context(), paid.ID, "0xtx", false, now); err != nil {
			t.Fatal(err)
		}
	}
	later := now.Add(time.Minute)
	if _, err := f.Sweep(t.Context(), later, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := f.RecordNotPaid(t.Context(), lost.ID, later); err != nil {
		t.Fatal(err)
	}
	rows, err := f.pool.Query(t.Context(), `SELECT event||' '||(payload->>'state')||' '||(payload->>'price_microusd')||' '||COALESCE(payload->>'delivered','-') FROM app_webhook_deliveries ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	want := []string{"agent_purchase.not_paid not_paid 5 -", "agent_purchase.paid paid 5 false", "agent_purchase.refused refused 101 -", "agent_purchase.unknown unknown 5 -"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("deliveries %q, %v; want %q", got, err, want)
	}
}

func TestClaimUnsettled(t *testing.T) {
	f := open(t)
	f.policy(purchases.Scope{}, nil)
	var pay signer
	p := f.ask(f.want("a", 5), now, purchase.Approved, "")
	f.buy(p, &pay)
	later := now.Add(time.Minute)
	if _, err := f.Sweep(t.Context(), later, 10); err != nil {
		t.Fatal(err)
	}
	claim := func(at time.Time, network string, want int) []purchases.Unsettled {
		t.Helper()
		got, err := f.ClaimUnsettled(t.Context(), []string{network}, at, 10)
		if err != nil || len(got) != want {
			t.Fatalf("claimed %+v, %v; want %d", got, err, want)
		}
		return got
	}
	claim(later, "eip155:8453", 0)
	if got := claim(later, network, 1)[0]; got.ID != p.ID || got.WalletAddress != "0xwallet" || got.Asset != "0xusdc" || got.Nonce.String == "" {
		t.Fatalf("claimed %+v", got)
	}
	claim(later.Add(time.Minute), network, 0)
	claim(later.Add(api.AgentPurchaseRecheckAfter+time.Second), network, 1)
	if got, err := f.RecordTaken(t.Context(), p.ID, later); err != nil || got.State != string(purchase.Paid) || got.Delivered.Valid {
		t.Fatalf("taken: %+v, %v", got, err)
	}
	f.total("day", 0, 5)
}

func TestWhatPeopleSee(t *testing.T) {
	f := open(t)
	f.policy(purchases.Scope{}, nil)
	f.policy(purchases.Scope{Agent: some(agent)}, func(p *purchase.Policy) { p.MaxPerDay, p.MaxPerMonth = 50, 0 })
	var pay signer
	var ids []uuid.UUID
	for i := range 3 {
		p := f.ask(f.want(fmt.Sprint(i), 5), now.Add(time.Duration(i)*time.Second), purchase.Approved, "")
		f.buy(p, &pay)
		ids = append(ids, p.ID)
	}
	page, err := f.Purchases(t.Context(), org, purchases.Filter{Limit: 2})
	if err != nil || len(page) != 2 || page[0].ID != ids[2] || page[1].ID != ids[1] {
		t.Fatalf("page %+v, %v", page, err)
	}
	if rest, err := f.Purchases(t.Context(), org, purchases.Filter{Limit: 2, Before: some(ids[1]), State: "signed", Agent: some(agent)}); err != nil || len(rest) != 1 || rest[0].ID != ids[0] {
		t.Fatalf("next page %+v, %v", rest, err)
	}
	if none, err := f.Purchases(t.Context(), uuid.New(), purchases.Filter{Limit: 2}); err != nil || len(none) != 0 {
		t.Fatalf("another organization sees %+v, %v", none, err)
	}
	policies, err := f.Policies(t.Context(), org, now)
	if err != nil || len(policies) != 2 || policies[0].AgentID.Valid || policies[0].UsedTest.DayMicroUSD != 15 || policies[0].UsedTest.MonthMicroUSD != 15 || policies[0].Used.DayMicroUSD != 0 {
		t.Fatalf("policies %+v, %v", policies, err)
	}
	limits, err := f.Limits(t.Context(), page[0], now)
	if err != nil || len(limits) != 3 {
		t.Fatalf("limits %+v, %v", limits, err)
	}
	for _, l := range limits {
		if l.Used != 15 || l.Agent && l.Max != 50 {
			t.Fatalf("limit %+v", l)
		}
	}
	// Only a paused wallet is resumed, and a policy is cleared once.
	c, err := f.Connect(t.Context(), purchases.NewConnection{Account: account, Org: org, Provider: "fake", Wallet: "0xnew", Network: network})
	if err != nil {
		t.Fatal(err)
	}
	is(t, f.Resume(t.Context(), org, c.ID), purchases.ErrNotFound)
	is(t, f.ClearPolicyByID(t.Context(), uuid.New(), policies[1].ID), purchases.ErrNotFound)
	if err := f.ClearPolicyByID(t.Context(), org, policies[1].ID); err != nil {
		t.Fatal(err)
	}
	is(t, f.ClearPolicyByID(t.Context(), org, policies[1].ID), purchases.ErrNotFound)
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
