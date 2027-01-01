// Package purchase holds the rules for what an agent may buy from an outside
// seller with its customer's own wallet (ADR-20261231203032). It decides and
// describes; it moves no money and reads no database.
package purchase

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// State is where a purchase stands.
type State string

const (
	// Awaiting waits for a person.
	Awaiting State = "awaiting_approval"
	// Approved may be reserved, for the exact offer that was approved.
	Approved State = "approved"
	// Reserved holds the price against every limit. Nothing is signed.
	Reserved State = "reserved"
	// Signed has a payment that a seller may settle until it expires.
	Signed State = "signed"
	// Unknown was sent, and nobody knows whether the seller settled it. Its
	// price stays held.
	Unknown State = "unknown"
	// Paid was settled.
	Paid State = "paid"
	// NotPaid was not settled and never can be.
	NotPaid State = "not_paid"
	// Refused was stopped by a policy.
	Refused State = "refused"
	// Denied was stopped by a person.
	Denied State = "denied"
	// Expired waited too long for a person.
	Expired State = "expired"
)

// Valid reports whether s is one of the states above.
func (s State) Valid() bool {
	switch s {
	case Awaiting, Approved, Reserved, Signed, Unknown, Paid, NotPaid, Refused, Denied, Expired:
		return true
	}
	return false
}

// Policy says what may be bought. Amounts are millionths of a US dollar.
type Policy struct {
	MaxPerPurchase int64
	// MaxPerDay and MaxPerMonth bound UTC days and months. Zero sets no
	// total, which only a policy that narrows another one may do.
	MaxPerDay, MaxPerMonth int64
	// Sellers are hosts, exact or "*.example.com". A seller outside the list
	// needs a person.
	Sellers []string
	// AskAbove is the highest price that needs no person.
	AskAbove int64
	// TrustListedSellers keeps AskAbove in force after the run has read
	// outside content.
	TrustListedSellers bool
	ExpiresAt          time.Time
}

// ErrPolicy means a policy that a person wants to set is not valid.
var ErrPolicy = errors.New("invalid purchase policy")

// Validate checks a policy that a person wants to set. The organization's own
// policy has to name both totals.
func (p Policy) Validate(narrows bool, now time.Time) error {
	switch {
	case p.MaxPerPurchase < 1 || p.MaxPerPurchase > api.AgentPurchaseMaxMicroUSD:
		return fmt.Errorf("%w: max_per_purchase must be between 1 and %d", ErrPolicy, int64(api.AgentPurchaseMaxMicroUSD))
	case p.MaxPerDay < 0 || p.MaxPerMonth < 0 || p.MaxPerDay > api.AgentPurchaseTotalMaxMicroUSD || p.MaxPerMonth > api.AgentPurchaseTotalMaxMicroUSD:
		return fmt.Errorf("%w: totals must be between 0 and %d", ErrPolicy, int64(api.AgentPurchaseTotalMaxMicroUSD))
	case !narrows && (p.MaxPerDay == 0 || p.MaxPerMonth == 0):
		return fmt.Errorf("%w: the organization's policy needs max_per_day and max_per_month", ErrPolicy)
	case p.AskAbove < 0 || p.AskAbove > p.MaxPerPurchase:
		return fmt.Errorf("%w: ask_above must be between 0 and max_per_purchase", ErrPolicy)
	case len(p.Sellers) > api.AgentPurchaseSellersMax:
		return fmt.Errorf("%w: at most %d sellers", ErrPolicy, api.AgentPurchaseSellersMax)
	case !p.ExpiresAt.After(now) || p.ExpiresAt.After(now.AddDate(0, 0, api.AgentPurchasePolicyMaxDays)):
		return fmt.Errorf("%w: expires_at must be within %d days", ErrPolicy, api.AgentPurchasePolicyMaxDays)
	}
	for _, s := range p.Sellers {
		host, wild := strings.CutPrefix(s, "*.")
		// "*.com" would trust every seller there is.
		if !validHost(host) || wild && !strings.Contains(host, ".") {
			return fmt.Errorf("%w: %q is not a host such as api.example.com or *.example.com", ErrPolicy, s)
		}
	}
	return nil
}

func validHost(h string) bool {
	if len(h) == 0 || len(h) > 253 {
		return false
	}
	for label := range strings.SplitSeq(h, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' ||
			strings.ContainsFunc(label, func(r rune) bool { return r != '-' && (r < '0' || r > '9') && (r < 'a' || r > 'z') }) {
			return false
		}
	}
	return true
}

func (p Policy) lists(seller string) bool {
	return slices.ContainsFunc(p.Sellers, func(s string) bool {
		if domain, wild := strings.CutPrefix(s, "*"); wild {
			return len(seller) > len(domain) && strings.HasSuffix(seller, domain)
		}
		return s == seller
	})
}

// Listed reports whether every policy lists the seller. No policy lists none.
func Listed(policies []Policy, seller string) bool {
	return len(policies) > 0 && !slices.ContainsFunc(policies, func(p Policy) bool { return !p.lists(seller) })
}

// Offer is one exact thing to buy, at one price.
type Offer struct {
	// Seller is the host of the URL, never a name the seller gave itself.
	Seller, Method, URL, BodySHA256 string
	// Recipient, Network and Asset say where the money goes.
	Recipient, Network, Asset string
	MicroUSD                  int64
}

// Address reads the address of something to buy and gives it one spelling.
func Address(rawURL string) (*url.URL, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || !validHost(strings.ToLower(u.Hostname())) {
		return nil, errors.New("purchase: the address must be https, with a host name and without credentials or a fragment")
	}
	if u.Port() != "" && u.Port() != "443" {
		return nil, errors.New("purchase: the address must use port 443")
	}
	u.Host = strings.ToLower(u.Hostname())
	if u.Path == "" {
		u.Path = "/"
	}
	if len(u.String()) > api.AgentPurchaseURLMaxBytes {
		return nil, fmt.Errorf("purchase: the address is longer than %d bytes", api.AgentPurchaseURLMaxBytes)
	}
	return u, nil
}

// NewOffer reads the seller from the URL.
func NewOffer(method, rawURL string, body []byte, recipient, network, asset string, microUSD int64) (Offer, error) {
	u, err := Address(rawURL)
	if err != nil {
		return Offer{}, err
	}
	if microUSD < 1 {
		return Offer{}, errors.New("purchase: the price must be positive")
	}
	if recipient == "" || network == "" || asset == "" {
		return Offer{}, errors.New("purchase: the offer names no recipient, network or asset")
	}
	sum := sha256.Sum256(body)
	return Offer{Seller: u.Host, Method: strings.ToUpper(method), URL: u.String(), BodySHA256: hex.EncodeToString(sum[:]),
		Recipient: recipient, Network: network, Asset: asset, MicroUSD: microUSD}, nil
}

// Fingerprint names the thing bought, whatever it costs and whoever is paid.
// One line of runs buys it once unless a person agrees to buy it again.
func (o Offer) Fingerprint() string {
	h := sha256.New()
	for _, part := range []string{o.Method, o.URL, o.BodySHA256} {
		_, _ = fmt.Fprintf(h, "%d:%s", len(part), part)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Verdict is what the policies say about an offer.
type Verdict string

const (
	Allow  Verdict = "allow"
	Ask    Verdict = "ask"
	Refuse Verdict = "refuse"
)

// Reasons of a verdict other than Allow. They are stored and shown.
const (
	ReasonNoPolicy       = "no_policy"
	ReasonPolicyExpired  = "policy_expired"
	ReasonPrice          = "max_per_purchase"
	ReasonSeller         = "seller_not_listed"
	ReasonAskAbove       = "ask_above"
	ReasonOutsideContent = "outside_content"
	ReasonAgain          = "again"
	ReasonAgentPolicy    = "agent_policy"
	ReasonDay            = "max_per_day"
	ReasonMonth          = "max_per_month"
)

// Circumstances are what else decides whether a person is asked.
type Circumstances struct {
	// OutsideContent: the run has read content somebody else may have written.
	OutsideContent bool
	// Again: the same line of runs asks to buy the same thing once more.
	Again bool
	// Approve: the agent's own version asks a person about every purchase.
	Approve bool
}

// Decide applies every policy that covers the purchase. All have to agree, so
// one more policy can only make the answer stricter. Totals are not checked
// here: only the reservation can do that safely.
func Decide(policies []Policy, o Offer, c Circumstances, now time.Time) (Verdict, string) {
	if len(policies) == 0 {
		return Refuse, ReasonNoPolicy
	}
	for _, p := range policies {
		if !now.Before(p.ExpiresAt) {
			return Refuse, ReasonPolicyExpired
		}
		if o.MicroUSD > p.MaxPerPurchase {
			return Refuse, ReasonPrice
		}
	}
	if c.Again {
		return Ask, ReasonAgain
	}
	if c.Approve {
		return Ask, ReasonAgentPolicy
	}
	for _, p := range policies {
		switch {
		case !p.lists(o.Seller):
			return Ask, ReasonSeller
		case o.MicroUSD > p.AskAbove:
			return Ask, ReasonAskAbove
		case c.OutsideContent && !p.TrustListedSellers:
			return Ask, ReasonOutsideContent
		}
	}
	return Allow, ""
}

// ParseUSD reads an amount such as "0.05" exactly, in millionths of a dollar.
func ParseUSD(s string) (int64, error) {
	whole, part, _ := strings.Cut(s, ".")
	digits := func(s string) bool { return !strings.ContainsFunc(s, func(r rune) bool { return r < '0' || r > '9' }) }
	if whole == "" || len(whole) > 9 || len(part) > 6 || !digits(whole) || !digits(part) || strings.HasSuffix(s, ".") {
		return 0, fmt.Errorf("purchase: %q is not an amount in US dollars such as 0.05", s)
	}
	n, err := strconv.ParseInt(whole+part+strings.Repeat("0", 6-len(part)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("purchase: read amount: %w", err)
	}
	return n, nil
}

// FormatUSD writes an amount for a person: at least cents, and every digit
// that is not zero.
func FormatUSD(microUSD int64) string {
	s := fmt.Sprintf("%d.%06d", microUSD/1_000_000, microUSD%1_000_000)
	for strings.HasSuffix(s, "0") && len(s)-strings.IndexByte(s, '.') > 3 {
		s = s[:len(s)-1]
	}
	return "$" + s
}
