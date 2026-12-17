package productemail

import (
	"errors"
	"regexp"
	"slices"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

var recipientToken = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

func Seal(identity *agekey.Identity, id, token string) ([]byte, error) {
	if identity == nil {
		return nil, errors.New("product email recipient sealing unavailable")
	}
	return SealTo([]*agekey.Recipient{identity.Recipient()}, id, token)
}

// SealTo is Seal for several recipients: the account seal domain and the
// fleet recipient while the domain rolls out (ADR 20261022111812).
func SealTo(recipients []*agekey.Recipient, id, token string) ([]byte, error) {
	if len(recipients) == 0 || slices.Contains(recipients, nil) || !recipientToken.MatchString(token) {
		return nil, errors.New("product email recipient sealing unavailable")
	}
	return secretbox.SealTo(recipients, secretbox.Envelope{"PRODUCT_EMAIL_SUBSCRIPTION": id, "PRODUCT_EMAIL_RECIPIENT": token})
}
func Open(identities []*agekey.Identity, id string, sealed []byte) (string, error) {
	env, err := secretbox.OpenMulti(identities, sealed)
	if err != nil {
		return "", err
	}
	if len(env) != 2 || env["PRODUCT_EMAIL_SUBSCRIPTION"] != id || !recipientToken.MatchString(env["PRODUCT_EMAIL_RECIPIENT"]) {
		return "", errors.New("product email recipient binding invalid")
	}
	return env["PRODUCT_EMAIL_RECIPIENT"], nil
}
