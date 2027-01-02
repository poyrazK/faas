package outbound

import (
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

const agentPaymentSealNamespace = "agent_payment"

// AgePaymentSealer seals signed payments to outboundd's own seal domain
// (ADR-20261231203032 §5). Each one names its purchase inside, so one row's
// payment cannot be sent for another.
type AgePaymentSealer struct {
	Recipients []*agekey.Recipient
	Identities []*agekey.Identity
}

func (s AgePaymentSealer) Seal(purchase uuid.UUID, payment string) ([]byte, error) {
	sealed, err := secretbox.SealBytesTo(s.Recipients, agentPaymentSealNamespace, []byte(purchase.String()+" "+payment), api.AgentPurchaseSignedMaxBytes)
	if err != nil {
		return nil, fmt.Errorf("seal agent payment: %w", err)
	}
	return sealed, nil
}

func (s AgePaymentSealer) Open(purchase uuid.UUID, sealed []byte) (string, error) {
	namespace, plain, err := secretbox.OpenBytesMulti(s.Identities, sealed)
	if err != nil {
		return "", fmt.Errorf("open agent payment: %w", err)
	}
	payment, ok := strings.CutPrefix(string(plain), purchase.String()+" ")
	if namespace != agentPaymentSealNamespace || !ok {
		return "", errors.New("open agent payment: it belongs to something else")
	}
	return payment, nil
}
