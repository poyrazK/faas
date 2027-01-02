package outbound

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/net/http/httpguts"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/purchase"
	"github.com/onebox-faas/faas/pkg/purchase/x402"
	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/state/purchases"
)

// PaidFetch is the capability gateway's paid_fetch tool (ADR-20261231203032
// §6): request a URL and, if its seller asks for payment, pay from the
// customer's own wallet within the customer's purchase policy.
//
// A payment is stored before it is sent, and its price is held against every
// limit before it is signed. So wherever the process dies, what was sent is
// known, and the same payment is what a retry sends.
type PaidFetch struct {
	// On is the operator's switch. Off, the tool is never listed.
	On        bool
	Purchases PurchaseStore
	// Signers are the wallet providers, by a connection's provider.
	Signers map[string]WalletSigner
	Sealer  PaymentSealer
	Log     *slog.Logger
	Now     func() time.Time
	// Dial and TLS override the guarded public dialer and the system's
	// certificates, for tests only.
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
	TLS  *tls.Config
}

// PurchaseStore is what paid_fetch needs of purchases.Store.
type PurchaseStore interface {
	Buyer(ctx context.Context, account, run uuid.UUID, lease string) (purchases.Buyer, error)
	Request(ctx context.Context, r purchases.Request, now time.Time) (purchases.Purchase, bool, error)
	Reserve(ctx context.Context, id uuid.UUID, now time.Time) (purchases.Purchase, error)
	Release(ctx context.Context, id uuid.UUID, now time.Time) (purchases.Purchase, error)
	RecordSigned(ctx context.Context, id uuid.UUID, sig purchases.Signed, now time.Time) (purchases.Purchase, error)
	RecordPaid(ctx context.Context, id uuid.UUID, transaction string, delivered bool, now time.Time) (purchases.Purchase, error)
	ApplyAnswer(ctx context.Context, id uuid.UUID, now time.Time) (purchases.Purchase, bool, error)
	LinkApproval(ctx context.Context, p purchases.Purchase, approval uuid.UUID, until, now time.Time) error
	Limits(ctx context.Context, p purchases.Purchase, now time.Time) ([]purchases.Limit, error)
}

// WalletSigner asks a wallet's provider to sign one transfer. Gregale holds no
// wallet key.
type WalletSigner interface {
	// Sign returns the EIP-712 signature of the authorization in hex. The
	// provider checks it against its own policy too.
	Sign(ctx context.Context, wallet purchases.Connection, token x402.Token, auth x402.Authorization) (string, error)
}

// PaymentSealer encrypts a signed payment while it is stored: whoever reads
// one can settle it.
type PaymentSealer interface {
	Seal(purchase uuid.UUID, payment string) ([]byte, error)
	Open(purchase uuid.UUID, sealed []byte) (string, error)
}

func (p *PaidFetch) Name() string  { return api.AgentCapabilityPaidFetch }
func (p *PaidFetch) Enabled() bool { return p != nil && p.On }

func (p *PaidFetch) asksItself() {}

// CallTimeout leaves time for a person to decide and for the requests before
// and after that.
func (p *PaidFetch) CallTimeout(api.Plan) time.Duration {
	return api.AgentRunApprovalTimeoutSec*time.Second + approvalGrace + paidFetchRounds*api.AgentPurchaseAskTimeout + api.AgentPurchaseSignTimeout + api.AgentPurchasePayTimeout
}

func (p *PaidFetch) Description() string {
	return "Request an https URL and, if its seller asks for payment (HTTP 402, x402 with USDC), pay for it from the customer's wallet and return what was bought. " +
		"The customer's purchase policy decides which sellers and prices are allowed and when a person has to approve. " +
		"Give the highest price you accept. Payments cannot be undone. The same purchase is made once: ask again only if you need it a second time."
}

func (p *PaidFetch) InputSchema() map[string]any {
	text := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"url":       text("An https URL on port 443"),
			"method":    map[string]any{"type": "string", "enum": []string{http.MethodGet, http.MethodPost}, "description": "GET unless given. POST only to a seller the policy lists"},
			"headers":   map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Accept, Accept-Language and Content-Type only"},
			"body":      text("The body of a POST"),
			"max_price": text("The highest price to pay, in US dollars, such as 0.05"),
			"reason":    text("Why this is worth buying. The person who approves reads it"),
			"again":     map[string]any{"type": "boolean", "description": "Buy the same thing a second time. A person always has to approve"},
		},
		"required":             []string{"url", "max_price", "reason"},
		"additionalProperties": false,
	}
}

// paidRequest is one call's arguments, checked.
type paidRequest struct {
	url          *url.URL
	method, body string
	header       http.Header
	maxMicroUSD  int64
	reason       string
	again        bool
}

var paidFetchHeaders = map[string]bool{"Accept": true, "Accept-Language": true, "Content-Type": true}

func parsePaidRequest(raw json.RawMessage) (paidRequest, error) {
	var in struct {
		URL      string            `json:"url"`
		Method   string            `json:"method"`
		Headers  map[string]string `json:"headers"`
		Body     string            `json:"body"`
		MaxPrice string            `json:"max_price"`
		Reason   string            `json:"reason"`
		Again    bool              `json:"again"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return paidRequest{}, errors.New("arguments must be an object with url, max_price and reason, all strings")
	}
	out := paidRequest{method: in.Method, body: in.Body, header: http.Header{}, reason: strings.TrimSpace(in.Reason), again: in.Again}
	if out.method == "" {
		out.method = http.MethodGet
	}
	var err error
	if out.url, err = purchase.Address(strings.TrimSpace(in.URL)); err != nil {
		return paidRequest{}, err
	}
	if out.maxMicroUSD, err = purchase.ParseUSD(in.MaxPrice); err != nil {
		return paidRequest{}, err
	}
	switch {
	case out.method != http.MethodGet && out.method != http.MethodPost:
		return paidRequest{}, errors.New("method must be GET or POST")
	case out.method == http.MethodGet && out.body != "":
		return paidRequest{}, errors.New("only a POST has a body")
	case len(out.body) > api.AgentPurchaseBodyMaxBytes:
		return paidRequest{}, fmt.Errorf("body is longer than %d bytes", api.AgentPurchaseBodyMaxBytes)
	case out.reason == "" || utf8.RuneCountInString(out.reason) > api.AgentPurchasePurposeMaxRunes || safetext.Clean(out.reason) != out.reason:
		return paidRequest{}, fmt.Errorf("reason must be plain text of 1 to %d characters", api.AgentPurchasePurposeMaxRunes)
	}
	for name, value := range in.Headers {
		if name = http.CanonicalHeaderKey(name); !paidFetchHeaders[name] || !httpguts.ValidHeaderFieldValue(value) {
			return paidRequest{}, errors.New("headers may set only Accept, Accept-Language and Content-Type")
		}
		out.header.Set(name, value)
	}
	return out, nil
}

// Call makes the request, and pays when the seller asks for it. What the
// seller or a policy says is a result the agent reads; err is ours.
func (p *PaidFetch) Call(ctx context.Context, run AgentRunIdentity, raw json.RawMessage) (string, bool, error) {
	text, isErr, err := p.call(ctx, run, raw)
	if err != nil {
		p.log().ErrorContext(ctx, "paid_fetch failed", "run_id", run.RunID, "error", err)
	}
	if isErr {
		text = p.Name() + ": " + strings.TrimPrefix(text, p.Name()+": ")
	}
	return text, isErr, err
}

// paidFetchRounds is how often one call asks a seller for its price: once,
// and again after each of at most two answers of a person, because by then the
// offer may have changed.
const paidFetchRounds = 3

func (p *PaidFetch) call(ctx context.Context, run AgentRunIdentity, raw json.RawMessage) (string, bool, error) {
	req, err := parsePaidRequest(raw)
	if err != nil {
		return err.Error(), true, nil //nolint:nilerr // the refusal is the tool's answer.
	}
	for round := 1; ; round++ {
		again, text, isErr, err := p.round(ctx, run, req, round == paidFetchRounds)
		if !again || err != nil {
			return text, isErr, err
		}
	}
}

// round asks the seller once, and buys if nobody has to decide first. It
// reports again once a person approved: the seller's offer and the run are
// read anew, and only the same terms still have the approval.
func (p *PaidFetch) round(ctx context.Context, run AgentRunIdentity, req paidRequest, last bool) (again bool, text string, isErr bool, err error) {
	buyer, account, err := p.buyer(ctx, run)
	if errors.Is(err, purchases.ErrNotFound) {
		return false, "this run can buy nothing", true, nil
	}
	if err != nil {
		return false, "", false, err
	}
	if why := mayAsk(buyer, req); why != "" {
		return false, why, true, nil
	}
	askCtx, cancel := context.WithTimeout(ctx, api.AgentPurchaseAskTimeout)
	defer cancel()
	resp, err := p.send(askCtx, req, "", api.AgentPurchaseAskTimeout)
	if err != nil {
		return false, paidFetchFailure(err), true, nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusPaymentRequired {
		text, isErr, err = p.unpaid(resp)
		return false, text, isErr, err
	}
	challenge, err := x402.ParseChallenge(resp.Header.Get(x402.HeaderRequired))
	if err != nil {
		return false, "the seller asks for a payment that is not supported: " + err.Error(), true, nil
	}
	wallet, offer, why := choose(buyer, challenge, req)
	if why != "" {
		return false, why, true, nil
	}
	bought, why, err := p.request(ctx, run, req, buyer, account, wallet, offer)
	if err != nil || why != "" {
		return false, why, true, err
	}
	switch purchase.State(bought.State) {
	case purchase.Approved:
		text, isErr, err = p.buy(ctx, req, challenge, offer, wallet, bought)
		return false, text, isErr, err
	case purchase.Signed:
		if p.now().Before(bought.ExpiresAt) {
			text, isErr, err = p.payAgain(ctx, req, bought)
			return false, text, isErr, err
		}
	case purchase.Awaiting:
		if last {
			return false, "the seller keeps changing its offer while a person decides; nothing was paid", true, nil
		}
		_ = resp.Body.Close()
		approved, text, err := p.askPerson(ctx, bought)
		return approved, text, true, err
	}
	return false, standing(bought), true, nil
}

func (p *PaidFetch) request(ctx context.Context, run AgentRunIdentity, req paidRequest, buyer purchases.Buyer, account uuid.UUID, wallet purchases.Connection, offer x402.Offer) (purchases.Purchase, string, error) {
	thing, err := purchase.NewOffer(req.method, req.url.String(), []byte(req.body), offer.Recipient, offer.Token.Network, offer.Token.Asset, offer.MicroUSD)
	if err != nil {
		return purchases.Purchase{}, err.Error(), nil //nolint:nilerr // the refusal is the tool's answer.
	}
	asker, _ := ctx.Value(personAskerKey{}).(personAsker)
	bought, _, err := p.Purchases.Request(ctx, purchases.Request{Account: account, Org: buyer.Org, Agent: buyer.Agent, Connection: wallet.ID,
		Run: uuid.MustParse(run.RunID), Lineage: buyer.Lineage, Tenant: buyer.Tenant, Offer: thing, Purpose: req.reason,
		Circumstances: purchase.Circumstances{OutsideContent: buyer.OutsideContent, Again: req.again, Approve: asker.always}}, p.now())
	if errors.Is(err, purchases.ErrConnection) {
		return bought, walletGone, nil
	}
	if err != nil {
		return bought, "", fmt.Errorf("request purchase: %w", err)
	}
	return bought, "", nil
}

// askPerson waits until a person decides the purchase, and reports whether
// they approved it. An answer that an earlier call did not stay for counts.
func (p *PaidFetch) askPerson(ctx context.Context, bought purchases.Purchase) (bool, string, error) {
	asker, ok := ctx.Value(personAskerKey{}).(personAsker)
	if !ok {
		return false, standing(bought), nil
	}
	now, open, err := p.Purchases.ApplyAnswer(ctx, bought.ID, p.now())
	if err != nil {
		return false, "", fmt.Errorf("read purchase approval: %w", err)
	}
	if open {
		return false, fmt.Sprintf("another call is waiting for a person to approve paying %s to %s (purchase %s)", purchase.FormatUSD(now.PriceMicrousd), now.Seller, now.ID), nil
	}
	if now.State != string(purchase.Awaiting) {
		return now.State == string(purchase.Approved), standing(now), nil
	}
	detail, err := p.question(ctx, now)
	if err != nil {
		return false, "", err
	}
	outcome, approval, err := asker.ask(ctx, api.AgentRunApprovalReasonPurchase, detail, func(a ToolApproval) error {
		id, err := uuid.Parse(a.ID)
		if err != nil {
			return fmt.Errorf("read approval id: %w", err)
		}
		return p.Purchases.LinkApproval(ctx, now, id, a.ExpiresAt.Add(time.Minute), p.now())
	})
	if errors.Is(err, purchases.ErrState) {
		return false, "another call changed this purchase; nothing was paid by this one. Try again shortly", nil
	}
	if err != nil {
		return false, "", fmt.Errorf("ask about purchase: %w", err)
	}
	if outcome != ApprovalApproved && outcome != ApprovalDenied {
		return false, unapproved(p.Name(), outcome, approval) + "; nothing was paid", nil
	}
	now, _, err = p.Purchases.ApplyAnswer(ctx, bought.ID, p.now())
	if err != nil {
		return false, "", fmt.Errorf("apply purchase approval: %w", err)
	}
	return now.State == string(purchase.Approved), standing(now), nil
}

// question is what the person reads beside the call's arguments. All of it is
// ours or checked, so nothing in it can pose as Gregale: the agent's reason
// stays in the arguments.
func (p *PaidFetch) question(ctx context.Context, bought purchases.Purchase) (string, error) {
	limits, err := p.Purchases.Limits(ctx, bought, p.now())
	if err != nil {
		return "", fmt.Errorf("read purchase limits: %w", err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Pay %s to %s", purchase.FormatUSD(bought.PriceMicrousd), bought.Seller)
	if !bought.Livemode {
		b.WriteString(" on a test network, without real money")
	}
	fmt.Fprintf(&b, ". Asked because: %s.", strings.ReplaceAll(bought.Reason, "_", " "))
	for _, l := range limits {
		whose := "organization"
		switch {
		case l.Agent && l.Tenant:
			whose = "agent and customer"
		case l.Agent:
			whose = "agent"
		case l.Tenant:
			whose = "customer"
		}
		period := "today"
		if l.Reason == purchase.ReasonMonth {
			period = "this month"
		}
		fmt.Fprintf(&b, " Left %s for the %s: %s of %s.", period, whose, purchase.FormatUSD(max(l.Max-l.Used, 0)), purchase.FormatUSD(l.Max))
	}
	fmt.Fprintf(&b, " Purchase %s.", bought.ID)
	return b.String(), nil
}

const walletGone = "the wallet was paused, removed or changed; nothing was paid"

func (p *PaidFetch) buyer(ctx context.Context, run AgentRunIdentity) (purchases.Buyer, uuid.UUID, error) {
	account, err := uuid.Parse(run.AccountID)
	if err != nil {
		return purchases.Buyer{}, account, purchases.ErrNotFound
	}
	id, err := uuid.Parse(run.RunID)
	if err != nil {
		return purchases.Buyer{}, account, purchases.ErrNotFound
	}
	buyer, err := p.Purchases.Buyer(ctx, account, id, run.LeaseToken)
	if err != nil {
		return buyer, account, fmt.Errorf("read what the run may buy: %w", err)
	}
	return buyer, account, nil
}

// mayAsk checks what holds before the first request leaves. That request
// carries what the agent wrote, and nobody has approved anything yet, so a
// seller that no person listed gets no more than web_fetch would send it.
func mayAsk(buyer purchases.Buyer, req paidRequest) string {
	switch {
	case len(buyer.Policies) == 0:
		return "the customer has set no purchase policy, so nothing can be bought"
	case len(buyer.Wallets) == 0 && buyer.TestOnly:
		return "this is a test or development run, which pays only from a wallet on a test network, and none is connected"
	case len(buyer.Wallets) == 0:
		return "the customer has connected no wallet, so nothing can be bought"
	case (req.method != http.MethodGet || len(req.header) > 0) && !purchase.Listed(buyer.Policies, req.url.Host):
		return fmt.Sprintf("%s is not a seller that the purchase policy lists, so only a GET without headers can be sent to it", req.url.Host)
	}
	return ""
}

// choose picks the cheapest supported offer that a wallet can pay, from the
// first wallet that can pay any.
func choose(buyer purchases.Buyer, c x402.Challenge, req paidRequest) (purchases.Connection, x402.Offer, string) {
	if mediaType, _, err := mime.ParseMediaType(c.MIMEType); err == nil && !webFetchText(mediaType) {
		return purchases.Connection{}, x402.Offer{}, fmt.Sprintf("the seller sells %q, which this tool cannot return, so nothing was paid", mediaType)
	}
	for _, wallet := range buyer.Wallets {
		var best x402.Offer
		for _, o := range c.Offers {
			if o.Token.Network == wallet.Network && o.Token.Livemode == wallet.Livemode && (best.MicroUSD == 0 || o.MicroUSD < best.MicroUSD) {
				best = o
			}
		}
		switch {
		case best.MicroUSD == 0:
		case best.MicroUSD > req.maxMicroUSD:
			return wallet, best, fmt.Sprintf("the price is %s and max_price is %s, so nothing was paid", purchase.FormatUSD(best.MicroUSD), purchase.FormatUSD(req.maxMicroUSD))
		default:
			return wallet, best, ""
		}
	}
	why := "the seller accepts no payment that the connected wallets can make"
	if len(c.Unsupported) > 0 {
		why += "; not supported: " + strings.Join(c.Unsupported[:min(len(c.Unsupported), 3)], ", ")
	}
	return purchases.Connection{}, x402.Offer{}, why
}

// buy holds the price, has the payment signed, stores it and sends it. A
// failure before it is stored gives the price back: nothing was sent.
func (p *PaidFetch) buy(ctx context.Context, req paidRequest, c x402.Challenge, offer x402.Offer, wallet purchases.Connection, bought purchases.Purchase) (string, bool, error) {
	signer := p.Signers[wallet.Provider]
	if signer == nil {
		return "the wallet's provider is not available; nothing was paid", true, nil
	}
	held, err := p.Purchases.Reserve(ctx, bought.ID, p.now())
	if err != nil {
		return reserveFailure(bought, err)
	}
	payment, signed, err := p.sign(ctx, signer, c, offer, wallet, held.ID)
	if err == nil {
		_, err = p.Purchases.RecordSigned(ctx, held.ID, signed, p.now())
	}
	if err != nil {
		p.log().WarnContext(ctx, "paid_fetch: purchase not signed", "purchase_id", held.ID, "error", err)
		release, done := context.WithTimeout(context.WithoutCancel(ctx), capabilityChargeTimeout)
		defer done()
		// If this fails too, the sweep gives the price back.
		if _, err := p.Purchases.Release(release, held.ID, p.now()); err != nil {
			p.log().WarnContext(ctx, "paid_fetch: purchase not released", "purchase_id", held.ID, "error", err)
		}
		return "the wallet did not sign the payment, so nothing was paid; try again later", true, nil
	}
	return p.pay(ctx, req, held, payment)
}

func (p *PaidFetch) sign(ctx context.Context, signer WalletSigner, c x402.Challenge, offer x402.Offer, wallet purchases.Connection, id uuid.UUID) (string, purchases.Signed, error) {
	ctx, cancel := context.WithTimeout(ctx, api.AgentPurchaseSignTimeout)
	defer cancel()
	auth := x402.Authorize(offer, wallet.WalletAddress, id.String(), p.now())
	signature, err := signer.Sign(ctx, wallet, offer.Token, auth)
	if err != nil {
		return "", purchases.Signed{}, fmt.Errorf("sign payment: %w", err)
	}
	payment, err := c.Payment(offer, auth, signature)
	if err != nil {
		return "", purchases.Signed{}, fmt.Errorf("write payment: %w", err)
	}
	sealed, err := p.Sealer.Seal(id, payment)
	if err != nil {
		return "", purchases.Signed{}, fmt.Errorf("seal payment: %w", err)
	}
	return payment, purchases.Signed{Sealed: sealed, Nonce: auth.Nonce, ValidUntil: time.Unix(auth.ValidBefore, 0)}, nil
}

// payAgain sends the stored payment once more. It is the same authorization,
// so the seller can settle it only once however often it arrives.
func (p *PaidFetch) payAgain(ctx context.Context, req paidRequest, bought purchases.Purchase) (string, bool, error) {
	payment, err := p.Sealer.Open(bought.ID, bought.SignedPayment)
	if err != nil {
		return "", false, fmt.Errorf("open stored payment: %w", err)
	}
	return p.pay(ctx, req, bought, payment)
}

// pay sends the request with its payment. Only a receipt that says the
// payment was settled ends the purchase. After anything else the seller can
// still settle it, so its price stays held.
func (p *PaidFetch) pay(ctx context.Context, req paidRequest, bought purchases.Purchase, payment string) (string, bool, error) {
	sendCtx, cancel := context.WithTimeout(ctx, api.AgentPurchasePayTimeout)
	defer cancel()
	price := purchase.FormatUSD(bought.PriceMicrousd)
	held := fmt.Sprintf("%s stays counted against the limits until it is known whether the seller took the payment (purchase %s)", price, bought.ID)
	resp, err := p.send(sendCtx, req, payment, api.AgentPurchasePayTimeout)
	if err != nil {
		return fmt.Sprintf("a payment was sent and no answer came back: %s. %s. The same call within a minute sends the same payment, not a second one", paidFetchFailure(err), held), true, nil
	}
	defer func() { _ = resp.Body.Close() }()
	receipt := x402.ParseReceipt(resp.Header.Get(x402.HeaderResponse))
	delivered := resp.StatusCode >= 200 && resp.StatusCode < 300
	if receipt.Settled {
		record, done := context.WithTimeout(context.WithoutCancel(ctx), capabilityChargeTimeout)
		defer done()
		if _, err := p.Purchases.RecordPaid(record, bought.ID, receipt.Transaction, delivered, p.now()); err != nil {
			// The price stays held, so the limits still count it.
			p.log().ErrorContext(ctx, "paid_fetch: payment not recorded", "purchase_id", bought.ID, "error", err)
		}
	}
	if resp.StatusCode == http.StatusPaymentRequired {
		why := "the seller did not accept the payment"
		if receipt.Reason != "" {
			why += fmt.Sprintf(" and says %q", receipt.Reason)
		}
		return why + ". " + held, true, nil
	}
	text, isErr, err := webResult(p.Name(), resp)
	if err != nil {
		return "", false, err
	}
	note := fmt.Sprintf("Paid %s to %s (purchase %s).", price, bought.Seller, bought.ID)
	if !receipt.Settled {
		note = "The seller sent no receipt. " + held + "."
	}
	return note + "\n" + text, isErr || !delivered, nil
}

// unpaid returns the answer of a seller that asked for no payment.
func (p *PaidFetch) unpaid(resp *http.Response) (string, bool, error) {
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		location, err := resp.Location()
		if err != nil {
			return "the page moved without saying where; nothing was paid", true, nil //nolint:nilerr // The seller's fault: the agent reads it.
		}
		return fmt.Sprintf("the page moved to %q; nothing was paid. Request that address if you trust it", safetext.Truncate(location.String(), api.AgentPurchaseURLMaxBytes)), true, nil
	}
	text, isErr, err := webResult(p.Name(), resp)
	if err != nil || isErr {
		return text, isErr, err
	}
	return "The seller asked for no payment; nothing was paid.\n" + text, false, nil
}

// send makes one request, with a payment or without, and follows no redirect:
// a payment must not reach another address than the one it was approved for.
func (p *PaidFetch) send(ctx context.Context, in paidRequest, payment string, wait time.Duration) (*http.Response, error) {
	var body io.Reader
	if in.method == http.MethodPost {
		body = strings.NewReader(in.body)
	}
	req, err := http.NewRequestWithContext(ctx, in.method, in.url.String(), body)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header = in.header.Clone()
	req.Header.Set("User-Agent", webUserAgent)
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", webAccept)
	}
	if payment != "" {
		req.Header.Set(x402.HeaderSignature, payment)
	}
	transport := webTransport(p.Dial, wait)
	transport.TLSClientConfig = p.TLS
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("send request: %w", err)
	}
	return resp, nil
}

func paidFetchFailure(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "the seller did not answer in time"
	}
	return webFetchFailure(err)
}

// reserveFailure says why an allowed purchase was not made after all.
func reserveFailure(bought purchases.Purchase, err error) (string, bool, error) {
	var refused *purchases.RefusedError
	switch {
	case errors.As(err, &refused) && refused.Limit > 0:
		return fmt.Sprintf("the policy's %s is %s and %s of it is used, so %s was not paid", refused.Reason, purchase.FormatUSD(refused.Limit),
			purchase.FormatUSD(refused.Used), purchase.FormatUSD(bought.PriceMicrousd)), true, nil
	case errors.As(err, &refused):
		bought.State, bought.Reason = string(purchase.Refused), refused.Reason
		return standing(bought), true, nil
	case errors.Is(err, purchases.ErrApproval):
		bought.State = string(purchase.Awaiting)
		return standing(bought), true, nil
	case errors.Is(err, purchases.ErrConnection):
		return walletGone, true, nil
	case errors.Is(err, purchases.ErrState):
		bought.State = string(purchase.Reserved)
		return standing(bought), true, nil
	}
	return "", false, fmt.Errorf("reserve purchase: %w", err)
}

// standing says where a purchase stands that this call does not move on.
func standing(p purchases.Purchase) string {
	price := purchase.FormatUSD(p.PriceMicrousd)
	switch purchase.State(p.State) {
	case purchase.Awaiting:
		return fmt.Sprintf("a person has to approve paying %s to %s first (purchase %s); nothing was paid. Make the same call again to ask them", price, p.Seller, p.ID)
	case purchase.Denied:
		return fmt.Sprintf("a person said no to this purchase from %s (purchase %s), and that holds for this run and the runs it continues; nothing was paid. Do not ask again", p.Seller, p.ID)
	case purchase.Refused:
		return fmt.Sprintf("the customer's policy refuses paying %s to %s: %s; nothing was paid", price, p.Seller, p.Reason)
	case purchase.Reserved:
		return fmt.Sprintf("another call is making this purchase now (purchase %s); try again shortly", p.ID)
	case purchase.Paid:
		return fmt.Sprintf("this was already bought for %s (purchase %s), so it was not paid again. Set again to true only if you need it a second time", price, p.ID)
	default:
		return fmt.Sprintf("a payment of %s for this was sent earlier, and it is not known whether the seller took it (purchase %s). It is not paid again unless a person approves: set again to true to ask", price, p.ID)
	}
}

func (p *PaidFetch) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *PaidFetch) log() *slog.Logger {
	if p.Log != nil {
		return p.Log
	}
	return slog.Default()
}
