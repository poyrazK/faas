// Package agekey holds the age identities and recipients Gregale seals with,
// of either kind: classic X25519 or hybrid post-quantum ML-KEM-768 + X25519
// (ADR-20261203090749).
//
// Every package names *agekey.Identity and *agekey.Recipient instead of
// age's concrete X25519 types, so a seal domain can move to a hybrid key by
// rotation without touching its readers and writers again. Both types
// implement the age interfaces (age.Identity, age.Recipient and
// age.RecipientWithLabels), so they pass straight to age.Encrypt and
// age.Decrypt. Delegating the labels keeps age's refusal to seal one file to
// a hybrid and a classic recipient together.
package agekey

import (
	"errors"
	"fmt"
	"strings"

	"filippo.io/age"
)

// Kind says which key agreement an identity or recipient uses.
type Kind string

const (
	// Classic is age's X25519 key: "age1…" / "AGE-SECRET-KEY-1…".
	Classic Kind = "classic"
	// Hybrid is age's ML-KEM-768 + X25519 key: "age1pq1…" /
	// "AGE-SECRET-KEY-PQ-1…". It stays secure against a quantum computer.
	Hybrid Kind = "pq"
)

const (
	hybridRecipientPrefix = "age1pq1"
	hybridIdentityPrefix  = "AGE-SECRET-KEY-PQ-1"
)

// Identity is a private age identity of either kind.
type Identity struct {
	id        age.Identity
	kind      Kind
	encoded   string
	recipient *Recipient
}

// Recipient is a public age recipient of either kind.
type Recipient struct {
	r       age.Recipient
	kind    Kind
	encoded string
}

var (
	_ age.Identity            = (*Identity)(nil)
	_ age.Recipient           = (*Recipient)(nil)
	_ age.RecipientWithLabels = (*Recipient)(nil)
)

// ParseIdentity parses an identity of either kind. age's error is wrapped,
// so errors.Is and its message still reach the caller. It never quotes the
// key.
func ParseIdentity(s string) (*Identity, error) {
	if strings.HasPrefix(strings.ToUpper(s), hybridIdentityPrefix) {
		id, err := age.ParseHybridIdentity(s)
		if err != nil {
			return nil, fmt.Errorf("agekey: parse %s identity: %w", Hybrid, err)
		}
		return fromHybrid(id), nil
	}
	id, err := age.ParseX25519Identity(s)
	if err != nil {
		return nil, fmt.Errorf("agekey: parse %s identity: %w", Classic, err)
	}
	return fromClassic(id), nil
}

// ParseRecipient parses a recipient of either kind, wrapping age's error.
func ParseRecipient(s string) (*Recipient, error) {
	if strings.HasPrefix(strings.ToLower(s), hybridRecipientPrefix) {
		r, err := age.ParseHybridRecipient(s)
		if err != nil {
			return nil, fmt.Errorf("agekey: parse %s recipient: %w", Hybrid, err)
		}
		return &Recipient{r: r, kind: Hybrid, encoded: r.String()}, nil
	}
	// Classic recipients stay readable until every seal domain has rotated to a
	// hybrid key (ADR-20261203090749); this package is the one place allowed to
	// name age's X25519 API.
	r, err := age.ParseX25519Recipient(s) //nolint:staticcheck // SA1019: classic keys are still in use, see above.
	if err != nil {
		return nil, fmt.Errorf("agekey: parse %s recipient: %w", Classic, err)
	}
	return &Recipient{r: r, kind: Classic, encoded: r.String()}, nil
}

// GenerateClassicIdentity returns a new X25519 identity.
func GenerateClassicIdentity() (*Identity, error) {
	id, err := age.GenerateX25519Identity() //nolint:staticcheck // SA1019: classic keys are still issued for seal domains that have not rotated (ADR-20261203090749).
	if err != nil {
		return nil, fmt.Errorf("agekey: generate %s identity: %w", Classic, err)
	}
	return fromClassic(id), nil
}

// GenerateHybridIdentity returns a new ML-KEM-768 + X25519 identity.
func GenerateHybridIdentity() (*Identity, error) {
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		return nil, fmt.Errorf("agekey: generate %s identity: %w", Hybrid, err)
	}
	return fromHybrid(id), nil
}

// Generate returns a new identity of kind.
func Generate(kind Kind) (*Identity, error) {
	switch kind {
	case Classic:
		return GenerateClassicIdentity()
	case Hybrid:
		return GenerateHybridIdentity()
	default:
		return nil, fmt.Errorf("agekey: unknown key kind %q", kind)
	}
}

// ParseKind validates a key kind from configuration or a flag.
func ParseKind(s string) (Kind, error) {
	switch k := Kind(strings.TrimSpace(s)); k {
	case Classic, Hybrid:
		return k, nil
	default:
		return "", fmt.Errorf("agekey: key kind %q is not one of %s, %s", s, Classic, Hybrid)
	}
}

// FromAge wraps an identity returned by age.ParseIdentities. It reports false
// for a kind Gregale does not seal with (scrypt, plugins).
func FromAge(id age.Identity) (*Identity, bool) {
	switch v := id.(type) {
	case *Identity:
		return v, v != nil
	case *age.X25519Identity:
		if v == nil {
			return nil, false
		}
		return fromClassic(v), true
	case *age.HybridIdentity:
		if v == nil {
			return nil, false
		}
		return fromHybrid(v), true
	default:
		return nil, false
	}
}

func fromClassic(id *age.X25519Identity) *Identity {
	r := id.Recipient()
	return &Identity{
		id:        id,
		kind:      Classic,
		encoded:   id.String(),
		recipient: &Recipient{r: r, kind: Classic, encoded: r.String()},
	}
}

func fromHybrid(id *age.HybridIdentity) *Identity {
	r := id.Recipient()
	return &Identity{
		id:        id,
		kind:      Hybrid,
		encoded:   id.String(),
		recipient: &Recipient{r: r, kind: Hybrid, encoded: r.String()},
	}
}

// Unwrap implements age.Identity.
func (i *Identity) Unwrap(stanzas []*age.Stanza) ([]byte, error) {
	return i.id.Unwrap(stanzas)
}

// Recipient returns the public half of i.
func (i *Identity) Recipient() *Recipient { return i.recipient }

// String returns the identity's encoding. It is secret.
func (i *Identity) String() string { return i.encoded }

// Kind returns the key agreement i uses.
func (i *Identity) Kind() Kind { return i.kind }

// Wrap implements age.Recipient.
func (r *Recipient) Wrap(fileKey []byte) ([]*age.Stanza, error) {
	return r.r.Wrap(fileKey)
}

// WrapWithLabels implements age.RecipientWithLabels by delegating, so that
// age refuses to seal one file to recipients of different kinds.
func (r *Recipient) WrapWithLabels(fileKey []byte) ([]*age.Stanza, []string, error) {
	if l, ok := r.r.(age.RecipientWithLabels); ok {
		return l.WrapWithLabels(fileKey)
	}
	s, err := r.r.Wrap(fileKey)
	return s, nil, err
}

// String returns the recipient's encoding. It is public.
func (r *Recipient) String() string { return r.encoded }

// Kind returns the key agreement r uses.
func (r *Recipient) Kind() Kind { return r.kind }

// Stanza types age writes for each kind ("-> X25519 …", "-> mlkem768x25519 …").
const (
	classicStanza = "X25519"
	hybridStanza  = "mlkem768x25519"
)

// SealedKinds reads the recipient stanzas in a sealed value's header and
// reports which kinds it was sealed to, without any key. A value written
// before ADR-20261203090749 reports Classic; once re-sealed, Hybrid. A blob
// that is not an age file reports neither.
func SealedKinds(blob []byte) (classic, hybrid bool) {
	const intro = "age-encryption.org/v1\n"
	if len(blob) < len(intro) || string(blob[:len(intro)]) != intro {
		return false, false
	}
	rest := blob[len(intro):]
	for len(rest) > 0 {
		line := rest
		if i := indexNewline(rest); i >= 0 {
			line, rest = rest[:i], rest[i+1:]
		} else {
			rest = nil
		}
		if len(line) >= 3 && string(line[:3]) == "---" {
			break
		}
		if len(line) < 3 || string(line[:3]) != "-> " {
			continue
		}
		typ := line[3:]
		if i := indexSpace(typ); i >= 0 {
			typ = typ[:i]
		}
		switch string(typ) {
		case classicStanza:
			classic = true
		case hybridStanza:
			hybrid = true
		}
	}
	return classic, hybrid
}

func indexNewline(b []byte) int {
	for i, c := range b {
		if c == '\n' {
			return i
		}
	}
	return -1
}

func indexSpace(b []byte) int {
	for i, c := range b {
		if c == ' ' {
			return i
		}
	}
	return -1
}

// ErrMixedKinds is returned when recipients of different kinds would seal
// one value. age refuses it too; this names the reason earlier.
var ErrMixedKinds = errors.New("agekey: cannot seal to classic and post-quantum recipients together (ADR-20261203090749 §2)")

// SameKind reports ErrMixedKinds unless every non-nil recipient has the same
// kind.
func SameKind(recipients ...*Recipient) error {
	var first Kind
	for _, r := range recipients {
		if r == nil {
			continue
		}
		if first == "" {
			first = r.kind
			continue
		}
		if r.kind != first {
			return ErrMixedKinds
		}
	}
	return nil
}

// AgeIdentities converts ids for age.Decrypt, skipping nil entries.
func AgeIdentities(ids []*Identity) []age.Identity {
	out := make([]age.Identity, 0, len(ids))
	for _, id := range ids {
		if id != nil {
			out = append(out, id)
		}
	}
	return out
}

// AgeRecipients converts rs for age.Encrypt, skipping nil entries.
func AgeRecipients(rs []*Recipient) []age.Recipient {
	out := make([]age.Recipient, 0, len(rs))
	for _, r := range rs {
		if r != nil {
			out = append(out, r)
		}
	}
	return out
}
