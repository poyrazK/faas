// adr: 20261231203032

package outbound

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/purchase"
	"github.com/onebox-faas/faas/pkg/purchase/x402"
	"github.com/onebox-faas/faas/pkg/state/purchases"
	"github.com/onebox-faas/faas/pkg/state/purchases/purchasestest"
)

const (
	testSeller  = "example.com"
	testWallet  = "0x857b06519e91e3a54538791bdbb0e22373e36b66"
	testNetwork = "eip155:84532"
	testUSDC    = "0x036cbd53842c5426634e7929541ec2318f3dcf7e"
)

// signTransfer stands in for a wallet's signature.
func signTransfer(from, to, value, before, nonce string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{"wallet key", from, to, value, before, nonce}, " ")))
	return "0x" + strings.Repeat(hex.EncodeToString(sum[:]), 2) + "1b"
}

// fakeWallet signs whatever it is asked to.
type fakeWallet struct {
	mu     sync.Mutex
	signed int
	err    error
}

func (w *fakeWallet) Sign(_ context.Context, c purchases.Connection, _ x402.Token, a x402.Authorization) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err != nil {
		return "", w.err
	}
	w.signed++
	return signTransfer(c.WalletAddress, a.To, fmt.Sprint(a.MicroUSD), fmt.Sprint(a.ValidBefore), a.Nonce), nil
}

// x402Seller is a seller with its network: a nonce is settled once.
type x402Seller struct {
	t *testing.T
	*httptest.Server
	mu    sync.Mutex
	price string
	extra string
	// settled counts the transfers, and paid keeps the answer to each payment.
	settled int
	nonces  map[string]bool
	// asked and withPayment count requests.
	asked, withPayment int
	bodies             []string
	remembers          bool   // reads payment identifiers
	mode               string // "", "refuse", "lost", "silent", "error"
}

func newX402Seller(t *testing.T) *x402Seller {
	s := &x402Seller{t: t, price: "10000", nonces: map[string]bool{}}
	s.Server = httptest.NewTLSServer(s)
	t.Cleanup(s.Close)
	return s
}

func (s *x402Seller) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	s.bodies = append(s.bodies, string(body))
	switch r.URL.Path {
	case "/free":
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "free words")
		return
	case "/moved":
		http.Redirect(w, r, "https://elsewhere.example.net/", http.StatusFound)
		return
	}
	payment := r.Header.Get(x402.HeaderSignature)
	if payment == "" {
		s.asked++
		s.ask(w)
		return
	}
	s.withPayment++
	s.settle(w, payment)
}

func (s *x402Seller) ask(w http.ResponseWriter) {
	extensions := ""
	if s.remembers {
		extensions = `,"extensions":{"payment-identifier":{"info":{"required":false},"schema":{}}}`
	}
	w.Header().Set(x402.HeaderRequired, base64.StdEncoding.EncodeToString([]byte(`{"x402Version":2,"resource":{"url":"x","mimeType":"application/json"`+s.extra+`},"accepts":[{"scheme":"exact","network":"`+
		testNetwork+`","amount":"`+s.price+`","asset":"`+testUSDC+`","payTo":"0x209693Bc6afc0C5328bA36FaF03C514EF312287C","maxTimeoutSeconds":60}]`+extensions+`}`)))
	w.WriteHeader(http.StatusPaymentRequired)
}

func (s *x402Seller) settle(w http.ResponseWriter, payment string) {
	raw, err := base64.StdEncoding.DecodeString(payment)
	var p struct {
		Payload struct {
			Signature     string            `json:"signature"`
			Authorization map[string]string `json:"authorization"`
		} `json:"payload"`
	}
	if err != nil || json.Unmarshal(raw, &p) != nil {
		s.t.Errorf("unreadable payment %q", payment)
	}
	a := p.Payload.Authorization
	if p.Payload.Signature != signTransfer(a["from"], a["to"], a["value"], a["validBefore"], a["nonce"]) || a["value"] != s.price {
		s.t.Errorf("payment does not match its signature or the price: %s", raw)
	}
	receipt := func(v string) { w.Header().Set(x402.HeaderResponse, base64.StdEncoding.EncodeToString([]byte(v))) }
	if s.mode == "refuse" || s.nonces[a["nonce"]] && !s.remembers {
		receipt(`{"success":false,"errorReason":"not accepted"}`)
		w.WriteHeader(http.StatusPaymentRequired)
		return
	}
	if !s.nonces[a["nonce"]] {
		s.nonces[a["nonce"]] = true
		s.settled++
	}
	switch s.mode {
	case "lost":
		panic(http.ErrAbortHandler)
	case "error":
		receipt(`{"success":true,"transaction":"0x` + strings.Repeat("a1", 32) + `"}`)
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusInternalServerError)
		return
	case "silent":
	default:
		receipt(`{"success":true,"transaction":"0x` + strings.Repeat("a1", 32) + `"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"weather":"sunny"}`)
}

func (s *x402Seller) set(mode string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mode = mode
}

func (s *x402Seller) settledCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settled
}

type paidFixture struct {
	*testing.T
	pool    *pgxpool.Pool
	store   *purchases.Store
	seller  *x402Seller
	wallet  *fakeWallet
	tool    *PaidFetch
	run     AgentRunIdentity
	org     uuid.UUID
	account uuid.UUID
	agent   uuid.UUID
	now     time.Time
}

func newPaidFixture(t *testing.T, edit func(*purchase.Policy)) *paidFixture {
	t.Helper()
	f := &paidFixture{T: t, pool: purchasestest.Open(t), seller: newX402Seller(t), wallet: &fakeWallet{}, org: uuid.New(), account: uuid.New(), agent: uuid.New(),
		now: time.Now().UTC().Truncate(time.Second)}
	f.store = purchases.New(f.pool)
	f.exec(`INSERT INTO accounts VALUES ($1)`, f.account)
	f.exec(`INSERT INTO orgs VALUES ($1,true,$2)`, f.org, f.account)
	f.exec(`INSERT INTO agents VALUES ($1)`, f.agent)
	f.run = f.newRun("api")
	policy := purchase.Policy{MaxPerPurchase: 50_000, MaxPerDay: 1_000_000, MaxPerMonth: 5_000_000, AskAbove: 50_000, Sellers: []string{testSeller}, ExpiresAt: f.now.AddDate(0, 0, 30)}
	if edit != nil {
		edit(&policy)
	}
	if _, err := f.store.SetPolicy(t.Context(), f.account, purchases.Scope{Org: f.org}, policy, uuid.NullUUID{}, f.now); err != nil {
		t.Fatal(err)
	}
	c, err := f.store.Connect(t.Context(), purchases.NewConnection{Account: f.account, Org: f.org, Provider: "fake", Wallet: testWallet, Network: testNetwork})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.SetConnectionState(t.Context(), f.org, c.ID, purchases.ConnectionActive); err != nil {
		t.Fatal(err)
	}
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(f.seller.Certificate())
	f.tool = &PaidFetch{On: true, Purchases: f.store, Signers: map[string]WalletSigner{"fake": f.wallet}, Now: func() time.Time { return f.now },
		Sealer: AgePaymentSealer{Recipients: []*agekey.Recipient{identity.Recipient()}, Identities: []*agekey.Identity{identity}}, TLS: &tls.Config{RootCAs: roots},
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", f.seller.Listener.Addr().String())
		}}
	return f
}

func (f *paidFixture) exec(sql string, args ...any) {
	f.Helper()
	if _, err := f.pool.Exec(f.Context(), sql, args...); err != nil {
		f.Fatal(err)
	}
}

func (f *paidFixture) newRun(trigger string) AgentRunIdentity {
	f.Helper()
	id := uuid.New()
	f.exec(`INSERT INTO agent_runs (id,account_id,agent_id,trigger,lease_token) VALUES ($1,$2,$3,$4,'lease')`, id, f.account, f.agent, trigger)
	return AgentRunIdentity{AccountID: f.account.String(), RunID: id.String(), LeaseToken: "lease", AgentID: f.agent.String(), AgentVersion: 1}
}

const weather = `{"url":"https://example.com/weather","max_price":"0.05","reason":"the user asked for the weather"}`

func (f *paidFixture) call(args string) (string, bool) {
	f.Helper()
	text, isErr, err := f.tool.Call(f.Context(), f.run, []byte(args))
	if err != nil {
		f.Fatalf("paid_fetch %s: gateway fault %v", args, err)
	}
	return text, isErr
}

func (f *paidFixture) want(args string, isErr bool, parts ...string) {
	f.Helper()
	text, got := f.call(args)
	if got != isErr {
		f.Fatalf("paid_fetch %s: %q, error %v", args, text, got)
	}
	for _, part := range parts {
		if !strings.Contains(text, part) {
			f.Fatalf("paid_fetch %s: %q does not say %q", args, text, part)
		}
	}
}

// money checks what the seller took, what the day holds and spent, and that
// the totals match the purchases.
func (f *paidFixture) money(settled int, reserved, spent int64) {
	f.Helper()
	var r, s int64
	if err := f.pool.QueryRow(f.Context(), `SELECT COALESCE(sum(reserved_microusd),0), COALESCE(sum(spent_microusd),0) FROM agent_purchase_totals WHERE period='day'`).Scan(&r, &s); err != nil {
		f.Fatal(err)
	}
	if got := f.seller.settledCount(); got != settled || r != reserved || s != spent {
		f.Fatalf("the seller took %d payments, the day holds %d and spent %d; want %d, %d and %d", got, r, s, settled, reserved, spent)
	}
	if drift, err := f.store.Drift(f.Context(), 10); err != nil || len(drift) != 0 {
		f.Fatalf("drift %+v, %v", drift, err)
	}
}

func TestPaidFetchBuysOnce(t *testing.T) {
	f := newPaidFixture(t, nil)
	f.want(weather, false, "Paid $0.01 to example.com", "sunny")
	f.money(1, 0, 10_000)
	var state, transaction string
	var delivered bool
	if err := f.pool.QueryRow(t.Context(), `SELECT state, transaction, delivered FROM agent_purchases WHERE signed_payment IS NULL`).Scan(&state, &transaction, &delivered); err != nil ||
		state != "paid" || !delivered || len(transaction) != 66 {
		t.Fatalf("purchase %s %s %v, %v", state, transaction, delivered, err)
	}
	f.want(weather, true, "already bought")
	first := f.run
	f.run = f.newRun("api")
	f.exec(`INSERT INTO agent_run_continuations VALUES ($1,$2)`, f.run.RunID, first.RunID)
	f.want(weather, true, "already bought")
	f.want(strings.Replace(weather, "{", `{"again":true,`, 1), true, "a person has to approve")
	f.money(1, 0, 10_000)
	f.run = f.newRun("api") // another line of runs
	f.want(weather, false, "sunny")
	f.money(2, 0, 20_000)
}

func TestPaidFetchParallelCallsPayOnce(t *testing.T) {
	f := newPaidFixture(t, nil)
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			if _, _, err := f.tool.Call(t.Context(), f.run, []byte(weather)); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	f.money(1, 0, 10_000)
	if f.wallet.signed != 1 {
		t.Fatalf("%d signatures", f.wallet.signed)
	}
}

var errCrash = errors.New("the process died")

// dyingStore stops the call before or after one step, as a dead process would:
// nothing after it runs.
type dyingStore struct {
	*purchases.Store
	at string
}

func (d *dyingStore) die(step string) {
	if d.at == step {
		panic(errCrash)
	}
}

func (d *dyingStore) Request(ctx context.Context, r purchases.Request, now time.Time) (purchases.Purchase, bool, error) {
	p, again, err := d.Store.Request(ctx, r, now)
	d.die("requested")
	return p, again, err
}

func (d *dyingStore) Reserve(ctx context.Context, id uuid.UUID, now time.Time) (purchases.Purchase, error) {
	p, err := d.Store.Reserve(ctx, id, now)
	d.die("reserved")
	return p, err
}

func (d *dyingStore) RecordSigned(ctx context.Context, id uuid.UUID, s purchases.Signed, now time.Time) (purchases.Purchase, error) {
	d.die("signed")
	p, err := d.Store.RecordSigned(ctx, id, s, now)
	d.die("stored")
	return p, err
}

func (d *dyingStore) RecordPaid(ctx context.Context, id uuid.UUID, tx string, delivered bool, now time.Time) (purchases.Purchase, error) {
	d.die("answered")
	p, err := d.Store.RecordPaid(ctx, id, tx, delivered, now)
	d.die("recorded")
	return p, err
}

// A process that dies at any step, and a retry at once or after everything
// expired, never makes a second payment and never loses count of one.
func TestPaidFetchCrashAtEveryStep(t *testing.T) {
	for _, c := range []struct {
		at        string
		remembers bool
		// After a retry at once, and after the sweep and another retry.
		settled, settledLater int
		held, spent           int64
		heldLater, spentLater int64
	}{
		{at: "requested", settled: 1, spent: 10_000, settledLater: 1, spentLater: 10_000},
		// Nothing was sent, so once the hold runs out the thing can be bought.
		{at: "reserved", held: 10_000, settledLater: 1, spentLater: 10_000},
		{at: "signed", held: 10_000, settledLater: 1, spentLater: 10_000},
		// Stored but not sent: the retry sends the stored payment.
		{at: "stored", settled: 1, spent: 10_000, settledLater: 1, spentLater: 10_000},
		// Settled, but not recorded. A seller that reads payment identifiers
		// answers the same payment again; for any other the price stays held.
		{at: "answered", remembers: true, settled: 1, spent: 10_000, settledLater: 1, spentLater: 10_000},
		{at: "answered", settled: 1, held: 10_000, settledLater: 1, heldLater: 10_000},
		{at: "recorded", settled: 1, spent: 10_000, settledLater: 1, spentLater: 10_000},
	} {
		t.Run(fmt.Sprintf("%s/remembers=%v", c.at, c.remembers), func(t *testing.T) {
			f := newPaidFixture(t, nil)
			f.seller.remembers = c.remembers
			f.tool.Purchases = &dyingStore{Store: f.store, at: c.at}
			func() {
				defer func() {
					if got := recover(); got != errCrash {
						t.Fatalf("the call did not die: %v", got)
					}
				}()
				_, _, _ = f.tool.Call(t.Context(), f.run, []byte(weather))
			}()
			f.tool.Purchases = f.store
			f.now = f.now.Add(5 * time.Second)
			f.call(weather)
			f.money(c.settled, c.held, c.spent)
			f.now = f.now.Add(2 * api.AgentPurchaseReserveWait)
			if _, err := f.store.Sweep(t.Context(), f.now, 10); err != nil {
				t.Fatal(err)
			}
			f.call(weather)
			f.money(c.settledLater, c.heldLater, c.spentLater)
		})
	}
}

func TestPaidFetchUncertainAnswersStayHeld(t *testing.T) {
	for mode, c := range map[string]struct {
		settled int
		isErr   bool
		says    string
	}{
		"lost":   {1, true, "no answer came back"},
		"refuse": {0, true, `says "not accepted"`},
		"silent": {1, false, "The seller sent no receipt"},
	} {
		t.Run(mode, func(t *testing.T) {
			f := newPaidFixture(t, nil)
			f.seller.set(mode)
			f.want(weather, c.isErr, c.says, "$0.01 stays counted")
			f.money(c.settled, 10_000, 0)
			f.now = f.now.Add(2 * time.Minute)
			if _, err := f.store.Sweep(t.Context(), f.now, 10); err != nil {
				t.Fatal(err)
			}
			f.want(weather, true, "it is not known whether the seller took it")
			f.money(c.settled, 10_000, 0)
			if f.wallet.signed != 1 {
				t.Fatalf("%d signatures", f.wallet.signed)
			}
		})
	}
	f := newPaidFixture(t, nil)
	f.seller.set("error")
	f.want(weather, true, "Paid $0.01")
	f.money(1, 0, 10_000)
}

func TestPaidFetchFollowsThePolicy(t *testing.T) {
	for name, c := range map[string]struct {
		edit   func(*purchase.Policy)
		before func(*paidFixture)
		args   string
		says   string
	}{
		"price over the policy":    {edit: func(p *purchase.Policy) { p.MaxPerPurchase, p.AskAbove = 9_999, 0 }, says: "max_per_purchase"},
		"price over max_price":     {args: `{"url":"https://example.com/weather","max_price":"0.009","reason":"x"}`, says: "max_price is $0.009"},
		"over ask_above":           {edit: func(p *purchase.Policy) { p.AskAbove = 9_999 }, says: "a person has to approve"},
		"seller not listed":        {edit: func(p *purchase.Policy) { p.Sellers = nil }, says: "a person has to approve"},
		"daily limit":              {edit: func(p *purchase.Policy) { p.MaxPerDay = 9_999 }, says: "max_per_day is $0.009999 and $0.00 of it is used"},
		"outside content":          {before: tainted, says: "a person has to approve"},
		"the wallet does not sign": {before: func(f *paidFixture) { f.wallet.err = errors.New("no") }, says: "did not sign"},
		"no provider":              {before: func(f *paidFixture) { f.tool.Signers = nil }, says: "provider is not available"},
		"no wallet":                {before: func(f *paidFixture) { f.exec(`UPDATE agent_payment_connections SET state='paused'`) }, says: "connected no wallet"},
		"no policy":                {before: func(f *paidFixture) { f.exec(`UPDATE agent_purchase_policies SET cleared_at=now()`) }, says: "no purchase policy"},
		"real money in a test run": {before: func(f *paidFixture) {
			f.exec(`UPDATE agent_payment_connections SET provider='privy', livemode=true`)
			f.run = f.newRun("test")
		}, says: "test network"},
		"the run ended":             {before: func(f *paidFixture) { f.exec(`UPDATE agent_runs SET state='succeeded'`) }, says: "can buy nothing"},
		"something it cannot show":  {before: func(f *paidFixture) { f.seller.extra = `,"mimeType":"image/png"` }, says: "cannot return"},
		"an offer it cannot accept": {before: func(f *paidFixture) { f.seller.price = "0" }, says: "not supported"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newPaidFixture(t, c.edit)
			if c.before != nil {
				c.before(f)
			}
			if c.args == "" {
				c.args = weather
			}
			f.want(c.args, true, c.says)
			f.money(0, 0, 0)
			if f.seller.withPayment != 0 {
				t.Fatal("a payment was sent")
			}
		})
	}
	t.Run("outside content with a trusted seller", func(t *testing.T) {
		f := newPaidFixture(t, func(p *purchase.Policy) { p.TrustListedSellers = true })
		tainted(f)
		f.want(weather, false, "sunny")
		f.money(1, 0, 10_000)
	})
	t.Run("after a person approves", func(t *testing.T) {
		f := newPaidFixture(t, func(p *purchase.Policy) { p.AskAbove = 0 })
		f.want(weather, true, "a person has to approve")
		var id uuid.UUID
		if err := f.pool.QueryRow(t.Context(), `SELECT id FROM agent_purchases`).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.Answer(t.Context(), f.org, id, uuid.New(), true, f.now); err != nil {
			t.Fatal(err)
		}
		f.want(weather, false, "sunny")
		f.money(1, 0, 10_000)
	})
}

func tainted(f *paidFixture) {
	f.exec(`INSERT INTO agent_run_capability_summaries VALUES ($1,'web_fetch')`, f.run.RunID)
}

// What the agent wrote does not reach a seller that nobody listed.
func TestPaidFetchFirstRequest(t *testing.T) {
	f := newPaidFixture(t, nil)
	f.want(`{"url":"https://example.com/free","max_price":"1","reason":"x"}`, false, "nothing was paid", "free words")
	f.want(`{"url":"https://example.com/moved","max_price":"1","reason":"x"}`, true, "elsewhere.example.net", "nothing was paid")
	f.want(`{"url":"https://example.com/ask","method":"POST","headers":{"content-type":"application/json"},"body":"{\"q\":1}","max_price":"0.01","reason":"x"}`, false, "Paid $0.01")
	if n := len(f.seller.bodies); n != 4 || f.seller.bodies[2] != `{"q":1}` || f.seller.bodies[3] != `{"q":1}` {
		t.Fatalf("bodies %q", f.seller.bodies)
	}
	for _, args := range []string{
		`{"url":"https://other.example.net/","method":"POST","body":"secret","max_price":"1","reason":"x"}`,
		`{"url":"https://other.example.net/","headers":{"accept":"secret"},"max_price":"1","reason":"x"}`,
	} {
		f.want(args, true, "not a seller that the purchase policy lists")
	}
	for _, args := range []string{`{}`, `[]`, `{"url":"http://example.com/","max_price":"1","reason":"x"}`, `{"url":"https://example.com:8443/","max_price":"1","reason":"x"}`,
		`{"url":"https://example.com/","max_price":"a lot","reason":"x"}`, `{"url":"https://example.com/","max_price":"1","reason":""}`,
		`{"url":"https://example.com/","max_price":"1","reason":"x","body":"b"}`, `{"url":"https://example.com/","max_price":"1","reason":"x","method":"DELETE"}`,
		`{"url":"https://example.com/","max_price":"1","reason":"x","headers":{"authorization":"b"}}`, `{"url":"https://example.com/","max_price":"1","reason":"x","wallet":"b"}`} {
		f.want(args, true)
	}
	if n := len(f.seller.bodies); n != 4 {
		t.Fatalf("%d requests left, want 4", n)
	}
}

func TestAgePaymentSealerKeepsPaymentsApart(t *testing.T) {
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	s := AgePaymentSealer{Recipients: []*agekey.Recipient{identity.Recipient()}, Identities: []*agekey.Identity{identity}}
	one := uuid.New()
	sealed, err := s.Seal(one, "payment")
	if err != nil || strings.Contains(string(sealed), "payment") {
		t.Fatalf("sealed %q, %v", sealed, err)
	}
	if got, err := s.Open(one, sealed); err != nil || got != "payment" {
		t.Fatalf("opened %q, %v", got, err)
	}
	if _, err := s.Open(uuid.New(), sealed); err == nil {
		t.Fatal("another purchase opened it")
	}
}
