package apidserver

import (
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/secretbox"
)

// subjectKeyNamespace tags a sealed customer-user digest key.
const subjectKeyNamespace = "subject-key"

// subjectKeyMaxBytes bounds the sealed plaintext: a key is 32 bytes.
const subjectKeyMaxBytes = 64

// subjectKeySealer seals the per-account keys that turn a gateway subject
// hash into the stored user digest (account_subject_keys.key_sealed,
// ADR-20261209093623) as an account value (ADR 20261022111812): to the
// account domain, with the fleet recipient as legacy until the domain is
// domain-only, and opens them with apid's account identities. Only apid can
// then derive a user's digest.
type subjectKeySealer struct{}

func (subjectKeySealer) SealSubjectKey(key []byte) ([]byte, error) {
	recipients, err := accountRecipients(hostSecretRecipient())
	if err != nil {
		return nil, fmt.Errorf("subject key recipients: %w", err)
	}
	if len(recipients) == 0 {
		return nil, errors.New("subject key: no account recipient")
	}
	return secretbox.SealBytesTo(recipients, subjectKeyNamespace, key, subjectKeyMaxBytes)
}

func (subjectKeySealer) OpenSubjectKey(sealed []byte) ([]byte, error) {
	namespace, key, err := secretbox.OpenBytesMulti(accountIdentities(), sealed)
	if err != nil {
		return nil, fmt.Errorf("open subject key: %w", err)
	}
	if namespace != subjectKeyNamespace {
		return nil, fmt.Errorf("open subject key: namespace %q", namespace)
	}
	return key, nil
}
