package sealdomain

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// DefaultDir holds every domain identity on a node, mode 0700 root:root.
// Daemons never read it directly: systemd LoadCredential= copies only the
// unit's own domains into its credential directory.
const DefaultDir = "/etc/faas/secrets/domains"

// IdentityPath is the private identity of d under dir (mode 0400).
func IdentityPath(dir string, d Domain) string { return filepath.Join(dir, string(d)+".age") }

// PreviousIdentityPath is the rotation-overlap twin of IdentityPath (ADR-057).
func PreviousIdentityPath(dir string, d Domain) string {
	return IdentityPath(dir, d) + ".previous"
}

// RecipientPath is the public recipient of d under dir (mode 0444).
func RecipientPath(dir string, d Domain) string { return IdentityPath(dir, d) + ".pub" }

// CredentialName is the systemd credential that carries d's identity into
// a reader unit; the recipient credential appends "_recipient".
func CredentialName(d Domain) string {
	return "faas_seal_domain_" + strings.ReplaceAll(string(d), "-", "_")
}

// ErrNoIdentity means none of the given identity files exists.
var ErrNoIdentity = errors.New("sealdomain: no identity loaded")

// LoadReaderIdentities returns what a reader daemon opens envelopes with:
// the domain identity and its previous twin when present, then each legacy
// identity (fleet, host) and its previous twin when present. Legacy
// identities keep rows readable until the domain's re-seal completes; the
// contract step removes them from the unit. Empty paths are skipped, a
// missing file is skipped, and a file that exists but does not parse is an
// error. Duplicates are dropped. At least one identity must load.
func LoadReaderIdentities(domainPath string, legacyPaths ...string) ([]*agekey.Identity, error) {
	var out []*agekey.Identity
	seen := map[string]bool{}
	for _, p := range append([]string{domainPath}, legacyPaths...) {
		if p == "" {
			continue
		}
		for _, candidate := range []string{p, p + ".previous", p + "_previous"} {
			id, err := secretbox.LoadHostKey(candidate)
			if errors.Is(err, secretbox.ErrHostKeyNotFound) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("sealdomain: load identity %q: %w", candidate, err)
			}
			if r := id.Recipient().String(); !seen[r] {
				seen[r] = true
				out = append(out, id)
			}
		}
	}
	if len(out) == 0 {
		return nil, ErrNoIdentity
	}
	return out, nil
}

// WriteMode says which recipients a writer seals a domain's values to.
type WriteMode string

const (
	// WriteAuto seals to the domain and the fleet recipient when the
	// domain recipient is staged, and to the fleet recipient otherwise.
	WriteAuto WriteMode = ""
	// WriteFleet keeps sealing to the fleet recipient alone.
	WriteFleet WriteMode = "fleet"
	// WriteDual seals to the domain and the fleet recipient, so readers of
	// the previous release (which hold only the fleet identity) still open
	// every value and a rollback is safe.
	WriteDual WriteMode = "dual"
	// WriteDomain seals to the domain recipient alone. Only after every
	// reader holds the domain identity and the previous release has left
	// the rollback window.
	WriteDomain WriteMode = "domain"
)

// ParseWriteMode validates a mode from configuration.
func ParseWriteMode(s string) (WriteMode, error) {
	switch m := WriteMode(strings.TrimSpace(s)); m {
	case WriteAuto, WriteFleet, WriteDual, WriteDomain:
		return m, nil
	default:
		return "", fmt.Errorf("sealdomain: write mode %q is not one of fleet, dual, domain", s)
	}
}

// Recipients returns the recipients a writer seals to under mode. fleet is
// the shared fleet recipient; domain is nil until the domain is staged.
// Until ADR-20261203090749 slice 2 widens the storage limits, a post-quantum
// recipient among them is refused with secretbox.ErrHybridSealing, so a
// writer configured with one fails its boot (BootError) rather than every
// write.
func Recipients(mode WriteMode, domain, fleet *agekey.Recipient) ([]*agekey.Recipient, error) {
	out, err := recipients(mode, domain, fleet)
	if err != nil {
		return nil, err
	}
	for _, r := range out {
		if r.Kind() == agekey.Hybrid {
			return nil, fmt.Errorf("sealdomain: write mode %q: %w", mode, secretbox.ErrHybridSealing)
		}
	}
	return out, nil
}

func recipients(mode WriteMode, domain, fleet *agekey.Recipient) ([]*agekey.Recipient, error) {
	switch mode {
	case WriteDomain:
		if domain == nil {
			return nil, errors.New("sealdomain: write mode domain needs the domain recipient")
		}
		return []*agekey.Recipient{domain}, nil
	case WriteDual:
		if domain == nil || fleet == nil {
			return nil, errors.New("sealdomain: write mode dual needs the domain and fleet recipients")
		}
		if err := agekey.SameKind(domain, fleet); err != nil {
			return nil, fmt.Errorf("sealdomain: write mode dual: %w", err)
		}
		return []*agekey.Recipient{domain, fleet}, nil
	case WriteFleet:
		if fleet == nil {
			return nil, errors.New("sealdomain: write mode fleet needs the fleet recipient")
		}
		return []*agekey.Recipient{fleet}, nil
	case WriteAuto:
		if domain != nil && fleet != nil {
			if err := agekey.SameKind(domain, fleet); err != nil {
				return nil, fmt.Errorf("sealdomain: write mode auto seals to the domain and fleet recipients; set write mode domain before staging a domain recipient of another kind: %w", err)
			}
			return []*agekey.Recipient{domain, fleet}, nil
		}
		if fleet != nil {
			return []*agekey.Recipient{fleet}, nil
		}
		return nil, errors.New("sealdomain: no recipient staged")
	default:
		return nil, fmt.Errorf("sealdomain: unknown write mode %q", mode)
	}
}

// BootError is the error a writer's boot fails with, given what Recipients
// returned for mode, or nil. auto and fleet may boot before a recipient is
// staged: the first write fails instead. Any other mode that cannot pick
// recipients fails the boot. A kind error (IsKindError) fails the boot in
// every mode, auto included, because every write would fail with it
// (ADR-20261203090749 §2).
func BootError(mode WriteMode, err error) error {
	if err == nil {
		return nil
	}
	if IsKindError(err) {
		return err
	}
	if mode == WriteAuto || mode == WriteFleet {
		return nil
	}
	return err
}

// IsKindError reports whether err from Recipients is about the recipients'
// kinds rather than a missing recipient: a domain and fleet recipient of
// different kinds, which age refuses to seal one value to, or a post-quantum
// recipient before slice 2.
func IsKindError(err error) bool {
	return errors.Is(err, agekey.ErrMixedKinds) || errors.Is(err, secretbox.ErrHybridSealing)
}

// KeyID is the key id stored beside a value sealed to recipients, for a
// reader that re-keys by key id (s3-gatewayd re-seals any credential whose
// id is not its current key): the fleet recipient while the value still
// opens with it, else the first recipient (the domain).
func KeyID(recipients []*agekey.Recipient, fleet *agekey.Recipient) string {
	if fleet != nil {
		for _, r := range recipients {
			if r.String() == fleet.String() {
				return fleet.String()
			}
		}
	}
	if len(recipients) == 0 {
		return ""
	}
	return recipients[0].String()
}
