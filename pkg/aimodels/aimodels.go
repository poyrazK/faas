// Package aimodels owns the AI models Gregale supplies through the AI
// gateway: the operator's suppliers and models, each account's prepaid credit
// and monthly allowance, and the credit ledger. Admission and settlement read
// and charge the wallet in pkg/outbound's own transactions.
package aimodels

import (
	"errors"
	"net/url"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// Model kinds.
const (
	KindChat       = api.AIModelKindChat
	KindEmbeddings = api.AIModelKindEmbeddings
)

// Credit entry kinds.
const (
	EntryPurchase = "purchase"
	EntryRefund   = "refund"
	EntryGrant    = "grant"
)

// IntegrationOrigin is the stored origin of a Gregale-supplied integration.
// It never resolves: the gateway replaces it with the model's supplier.
const IntegrationOrigin = "https://gregale-models.invalid"

// Paths a Gregale-supplied integration serves.
const (
	PathChatCompletions = "/v1/chat/completions"
	PathEmbeddings      = "/v1/embeddings"
	PathModels          = "/v1/models"
)

var (
	ErrNotFound = errors.New("AI model resource not found")
	ErrInvalid  = errors.New("invalid AI model resource")
	ErrConflict = errors.New("AI model resource conflict")
	ErrLimit    = errors.New("outbound integration limit reached")
)

// The wire shapes live in pkg/api, which this package imports.
type (
	Supplier   = api.AIModelSupplier
	Model      = api.AISuppliedModel
	Allowances = api.AIModelAllowances
	Balance    = api.AIModelBalance
	Entry      = api.AIModelCreditEntry
)

// SupplierUpdate replaces a supplier's settings. A nil SealedKey keeps the
// stored key.
type SupplierUpdate struct {
	Name                     string
	Origin                   string
	ResaleApproval           string
	DailyCostLimitMillicents int64
	Enabled                  bool
	SealedKey                []byte
}

// Valid reports settings the store accepts.
func (u SupplierUpdate) Valid() bool {
	origin, err := url.Parse(u.Origin)
	return err == nil && origin.Scheme == "https" && origin.Host != "" && origin.User == nil &&
		!strings.ContainsAny(u.Origin, "?#") && api.ValidAIModelSupplierName(u.Name) && len(u.ResaleApproval) <= 500 &&
		u.DailyCostLimitMillicents >= 1 && u.DailyCostLimitMillicents <= api.MaxOutboundAICostMillicents
}
