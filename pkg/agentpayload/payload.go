// Package agentpayload binds a hosted tool payload to its account, field
// and logical record inside the authenticated account-domain envelope.
package agentpayload

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// ErrIdentity indicates a valid envelope bound to a different record.
var ErrIdentity = errors.New("agent payload identity mismatch")

// Keys resolves recipients and identities on use so rotation takes effect
// without retaining a private key on a store or in a serialized request.
type Keys struct {
	Recipients func() ([]*agekey.Recipient, error)
	Identities func(context.Context) []*agekey.Identity
}

func namespace(field string, ids []string) string {
	// Hash a framed tuple. Thread and provider IDs can contain delimiters.
	raw, _ := json.Marshal(ids)
	return fmt.Sprintf("agent-%s-%x", field, sha256.Sum256(raw))
}

// Seal preserves SQL NULL for optional fields. Enforce the original plaintext
// bound before adding the namespace and age envelope.
func (k Keys) Seal(field string, data []byte, limit int, ids ...string) ([]byte, error) {
	if data == nil {
		return nil, nil
	}
	if k.Recipients == nil || len(data) == 0 {
		return nil, errors.New("agent payload cannot be sealed")
	}
	recipients, err := k.Recipients()
	if err != nil {
		return nil, err
	}
	return secretbox.SealBytesTo(recipients, namespace(field, ids), data, limit)
}

func (k Keys) Open(ctx context.Context, field string, data []byte, ids ...string) ([]byte, error) {
	if data == nil {
		return nil, nil
	}
	if k.Identities == nil {
		return nil, errors.New("agent payload identities unavailable")
	}
	tag, raw, err := secretbox.OpenBytesMulti(k.Identities(ctx), data)
	if err != nil {
		return nil, err
	}
	if tag != namespace(field, ids) {
		return nil, ErrIdentity
	}
	return raw, nil
}
