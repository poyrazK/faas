// Package x402 reads and writes the headers of the x402 payment protocol,
// version 2, for a buyer (ADR-20261231203032 §6). It supports one way to pay:
// the scheme "exact" with USDC on Base, or on its test network, through
// EIP-3009 transferWithAuthorization. It signs nothing and sends nothing.
//
// Everything a seller sends is untrusted.
package x402

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

// The protocol's headers: the seller's offer, the buyer's payment and the
// seller's receipt.
const (
	HeaderRequired  = "Payment-Required"
	HeaderSignature = "Payment-Signature"
	HeaderResponse  = "Payment-Response"
)

const (
	version = 2
	// headerMax bounds a decoded header, and acceptsMax the offers read.
	headerMax  = 32 << 10
	acceptsMax = 20
	// shortestValidity is the shortest time to settle an offer may give:
	// signing, storing and sending the payment happen inside it.
	shortestValidity = 10 * time.Second
	// clockSkew is how far behind ours the network's clock may be.
	clockSkew         = time.Minute
	paymentIdentifier = "payment-identifier"
	sellerTextMax     = 200
	// signatureMax bounds a signature in hex. A key's own is 132 characters;
	// a smart wallet's can be longer.
	signatureMax = 8192
)

// Token is a dollar token that a purchase can be paid with, and the EIP-712
// domain its authorizations are signed for. The domain is ours, never the
// seller's: a wrong one could make a signature valid for something else.
type Token struct {
	Network, Asset, Name, Version string
	ChainID                       int64
	Livemode                      bool
}

// The networks of the tokens below, as x402 names them.
const (
	NetworkBase        = "eip155:8453"
	NetworkBaseSepolia = "eip155:84532"
)

// Every token here has six decimals, so its smallest unit is one millionth of
// a dollar, the unit purchases are counted in.
var tokens = []Token{
	{Network: NetworkBase, ChainID: 8453, Asset: "0x833589fcd6edb6e08f4c7c32d4f71b54bda02913", Name: "USD Coin", Version: "2", Livemode: true},
	{Network: NetworkBaseSepolia, ChainID: 84532, Asset: "0x036cbd53842c5426634e7929541ec2318f3dcf7e", Name: "USDC", Version: "2"},
}

var (
	addressPattern     = regexp.MustCompile(`^0x[0-9a-fA-F]{40}$`)
	amountPattern      = regexp.MustCompile(`^[1-9][0-9]{0,14}$`)
	signaturePattern   = regexp.MustCompile(`^0x[0-9a-fA-F]{130,}$`)
	transactionPattern = regexp.MustCompile(`^0x[0-9a-fA-F]{64}$`)
)

// ErrOffer means the seller's offer cannot be read as x402 version 2.
var ErrOffer = errors.New("x402: the seller's payment header cannot be read")

// Offer is one way to pay that this package supports.
type Offer struct {
	Token Token
	// Recipient is in lower case, so that one address has one spelling.
	Recipient string
	MicroUSD  int64
	// Validity is how long the seller wants a payment to stay valid.
	Validity time.Duration
	raw      json.RawMessage
}

// Challenge is what a seller asks for.
type Challenge struct {
	// Offers are the supported ways to pay, in the seller's order.
	Offers []Offer
	// Unsupported says why each other way to pay was left out.
	Unsupported []string
	// MIMEType is what the seller says it sells, or "".
	MIMEType   string
	resource   json.RawMessage
	identifier json.RawMessage
}

// ParseChallenge reads the Payment-Required header.
func ParseChallenge(header string) (Challenge, error) {
	raw, err := decode(header)
	if err != nil {
		return Challenge{}, err
	}
	var in struct {
		Version    int                        `json:"x402Version"`
		Resource   json.RawMessage            `json:"resource"`
		Accepts    []json.RawMessage          `json:"accepts"`
		Extensions map[string]json.RawMessage `json:"extensions"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return Challenge{}, fmt.Errorf("%w: %w", ErrOffer, err)
	}
	if in.Version != version {
		return Challenge{}, fmt.Errorf("%w: it uses version %d, and only %d is supported", ErrOffer, in.Version, version)
	}
	if len(in.Accepts) == 0 || len(in.Accepts) > acceptsMax {
		return Challenge{}, fmt.Errorf("%w: it has %d offers", ErrOffer, len(in.Accepts))
	}
	out := Challenge{resource: in.Resource, identifier: in.Extensions[paymentIdentifier]}
	var resource struct {
		MIMEType string `json:"mimeType"`
	}
	if json.Unmarshal(in.Resource, &resource) == nil {
		out.MIMEType = resource.MIMEType
	}
	for _, a := range in.Accepts {
		offer, why := parseOffer(a)
		if why != "" {
			out.Unsupported = append(out.Unsupported, why)
			continue
		}
		out.Offers = append(out.Offers, offer)
	}
	return out, nil
}

func parseOffer(raw json.RawMessage) (Offer, string) {
	var in struct {
		Scheme            string `json:"scheme"`
		Network           string `json:"network"`
		Amount            string `json:"amount"`
		Asset             string `json:"asset"`
		PayTo             string `json:"payTo"`
		MaxTimeoutSeconds int64  `json:"maxTimeoutSeconds"`
		Extra             struct {
			AssetTransferMethod string `json:"assetTransferMethod"`
		} `json:"extra"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return Offer{}, "an offer that cannot be read"
	}
	var token Token
	for _, t := range tokens {
		if t.Network == in.Network && strings.EqualFold(t.Asset, in.Asset) {
			token = t
		}
	}
	method := in.Extra.AssetTransferMethod
	switch {
	case in.Scheme != "exact":
		return Offer{}, "scheme " + quote(in.Scheme)
	case token.Network == "":
		return Offer{}, "token " + quote(in.Asset) + " on network " + quote(in.Network)
	case method != "" && method != "eip3009":
		return Offer{}, "transfer method " + quote(method)
	case !addressPattern.MatchString(in.PayTo) || strings.Trim(in.PayTo[2:], "0") == "":
		return Offer{}, "recipient " + quote(in.PayTo)
	case !amountPattern.MatchString(in.Amount):
		return Offer{}, "amount " + quote(in.Amount)
	case in.MaxTimeoutSeconds < int64(shortestValidity/time.Second):
		return Offer{}, fmt.Sprintf("a payment that is valid for only %d seconds", in.MaxTimeoutSeconds)
	}
	amount, err := strconv.ParseInt(in.Amount, 10, 64)
	if err != nil {
		return Offer{}, "amount " + quote(in.Amount)
	}
	validity := min(in.MaxTimeoutSeconds, api.AgentPurchaseValiditySeconds)
	return Offer{Token: token, Recipient: strings.ToLower(in.PayTo), MicroUSD: amount,
		Validity: time.Duration(validity) * time.Second, raw: raw}, ""
}

// Authorization is the transfer a wallet signs: this much, to this address,
// within this time, once. Whoever holds the signature can carry it out.
type Authorization struct {
	From, To string
	MicroUSD int64
	// ValidAfter and ValidBefore are Unix seconds.
	ValidAfter, ValidBefore int64
	// Nonce is 32 bytes in hex. The token settles one authorization per
	// wallet and nonce, ever.
	Nonce string
}

// Authorize describes the payment of offer from a wallet for one purchase.
// The nonce comes from the purchase, so even if a purchase were signed twice,
// the token would settle it once.
func Authorize(offer Offer, wallet, purchase string, now time.Time) Authorization {
	sum := sha256.Sum256([]byte("gregale agent purchase " + purchase))
	return Authorization{From: wallet, To: offer.Recipient, MicroUSD: offer.MicroUSD, Nonce: "0x" + hex.EncodeToString(sum[:]),
		ValidAfter: now.Add(-clockSkew).Unix(), ValidBefore: now.Add(offer.Validity).Unix()}
}

// Payment is the Payment-Signature header for a signed authorization. When
// the seller reads payment identifiers it carries one, so that sending the
// same payment again returns the first answer.
func (c Challenge) Payment(offer Offer, auth Authorization, signature string) (string, error) {
	if len(signature) > signatureMax || !signaturePattern.MatchString(signature) {
		return "", errors.New("x402: the wallet's signature cannot be read")
	}
	type authorization struct {
		From        string `json:"from"`
		To          string `json:"to"`
		Value       string `json:"value"`
		ValidAfter  string `json:"validAfter"`
		ValidBefore string `json:"validBefore"`
		Nonce       string `json:"nonce"`
	}
	type payload struct {
		Signature     string        `json:"signature"`
		Authorization authorization `json:"authorization"`
	}
	out := struct {
		Version    int                        `json:"x402Version"`
		Resource   json.RawMessage            `json:"resource,omitempty"`
		Accepted   json.RawMessage            `json:"accepted"`
		Payload    payload                    `json:"payload"`
		Extensions map[string]json.RawMessage `json:"extensions,omitempty"`
	}{Version: version, Resource: c.resource, Accepted: offer.raw, Payload: payload{Signature: signature, Authorization: authorization{
		From: auth.From, To: auth.To, Value: strconv.FormatInt(auth.MicroUSD, 10), ValidAfter: strconv.FormatInt(auth.ValidAfter, 10),
		ValidBefore: strconv.FormatInt(auth.ValidBefore, 10), Nonce: auth.Nonce}}}
	if len(c.identifier) > 0 {
		id, err := identify(c.identifier, "gregale_"+strings.TrimPrefix(auth.Nonce, "0x"))
		if err != nil {
			return "", err
		}
		out.Extensions = map[string]json.RawMessage{paymentIdentifier: id}
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return "", fmt.Errorf("x402: encode payment: %w", err)
	}
	return base64.StdEncoding.EncodeToString(raw), nil
}

// identify returns the seller's extension with our identifier in its info.
func identify(extension json.RawMessage, id string) (json.RawMessage, error) {
	var ext, info map[string]json.RawMessage
	if json.Unmarshal(extension, &ext) != nil || ext == nil {
		ext = map[string]json.RawMessage{}
	}
	if json.Unmarshal(ext["info"], &info) != nil || info == nil {
		info = map[string]json.RawMessage{}
	}
	var err error
	if info["id"], err = json.Marshal(id); err != nil {
		return nil, fmt.Errorf("x402: encode payment identifier: %w", err)
	}
	if ext["info"], err = json.Marshal(info); err != nil {
		return nil, fmt.Errorf("x402: encode payment identifier: %w", err)
	}
	raw, err := json.Marshal(ext)
	if err != nil {
		return nil, fmt.Errorf("x402: encode payment identifier: %w", err)
	}
	return raw, nil
}

// Receipt is what a seller says about a payment. Only Settled moves a
// purchase on: a seller has nothing to gain from saying it was paid, but may
// say it was not and settle the payment later.
type Receipt struct {
	Settled bool
	// Transaction is a transaction hash, or "" when the seller sent none.
	Transaction string
	// Reason is the seller's own words about a failure, shortened.
	Reason string
}

// ParseReceipt reads the Payment-Response header. One that is missing or
// cannot be read says nothing.
func ParseReceipt(header string) Receipt {
	raw, err := decode(header)
	if err != nil {
		return Receipt{}
	}
	var in struct {
		Success     bool   `json:"success"`
		Transaction string `json:"transaction"`
		Reason      string `json:"errorReason"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return Receipt{}
	}
	if !transactionPattern.MatchString(in.Transaction) {
		in.Transaction = ""
	}
	return Receipt{Settled: in.Success, Transaction: strings.ToLower(in.Transaction), Reason: safetext.TruncateRunes(in.Reason, sellerTextMax)}
}

func decode(header string) ([]byte, error) {
	if header == "" || len(header) > base64.StdEncoding.EncodedLen(headerMax) {
		return nil, fmt.Errorf("%w: it is empty or too large", ErrOffer)
	}
	raw, err := base64.StdEncoding.DecodeString(header)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrOffer, err)
	}
	return raw, nil
}

func quote(s string) string { return strconv.Quote(safetext.TruncateRunes(s, 80)) }
