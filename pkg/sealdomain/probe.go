package sealdomain

import (
	"bytes"
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// ProbeNamespace tags a domain probe so it cannot be replayed as any other
// envelope.
const ProbeNamespace = "seal_domain_probe"

const maxProbeBytes = 256

// hybridProbeSuffix keys a domain's post-quantum probe row.
const hybridProbeSuffix = "-pq"

// ProbeKey is the seal_domain_probe row that holds d's probe for keys of
// kind. A domain keeps one probe per kind (ADR-20261203090749 §2): while it
// moves to a hybrid key, writers still sealing to the classical recipient
// verify against the classical probe, and readers prove they hold the hybrid
// identity against the hybrid one, before any writer switches. The probe's
// plaintext names d either way.
func ProbeKey(d Domain, kind agekey.Kind) string {
	if kind == agekey.Hybrid {
		return string(d) + hybridProbeSuffix
	}
	return string(d)
}

// ProbeValue is the non-secret plaintext of d's probe.
func ProbeValue(d Domain) []byte { return []byte("gregale-seal-domain-v1:" + string(d)) }

// SealProbe seals d's probe to the domain recipient alone, so only a node
// that holds the domain identity can open it.
func SealProbe(d Domain, recipient *agekey.Recipient) ([]byte, error) {
	if recipient == nil {
		return nil, errors.New("sealdomain: probe needs the domain recipient")
	}
	return secretbox.SealBytes(recipient, ProbeNamespace, ProbeValue(d), maxProbeBytes)
}

// OpenProbe proves that identities open d's probe and that the probe names d.
func OpenProbe(d Domain, identities []*agekey.Identity, blob []byte) error {
	ns, plaintext, err := secretbox.OpenBytesMulti(identities, blob)
	if err != nil {
		return fmt.Errorf("sealdomain: open %s probe: %w", d, err)
	}
	if ns != ProbeNamespace || !bytes.Equal(plaintext, ProbeValue(d)) {
		return fmt.Errorf("sealdomain: %s probe has the wrong namespace or value", d)
	}
	return nil
}
