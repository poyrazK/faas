// Package sandboxtoken signs and verifies sandbox session tokens
// (ADR-20261027090013 §3). apid mints a token for one session of one account
// and tenant; the data plane verifies it without reading Postgres, and treats
// a session it no longer routes as revoked. A token is short-lived and never
// names anything a caller could widen: a changed field fails the signature.
//
// Tokens are Ed25519-signed. Only apid holds the private key, derived from
// its session key; gateways hold the public key they fetch from apid, so no
// gateway can mint a token (ADR-20261102191500).
package sandboxtoken

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"time"
)

// prefix versions the token format: sbx2.<key id>.<payload>.<signature>.
const prefix = "sbx2"

// previewPrefix marks a preview token (ADR-20261027090013 §11). It is its
// own format, not a claim in a data token, so no verifier of data tokens,
// old or new, accepts one.
const previewPrefix = "sbxp1"

// filePrefix marks a file link token (ADR-20261027090013 amendment "file
// links"), its own format like a preview token's.
const filePrefix = "sbxf1"

// keyInfo separates the sandbox signing key from every other use of the key
// it is derived from.
const keyInfo = "gregale sandbox session ed25519 v2"

// maxBytes bounds a token before any decoding; maxFileBytes a file link's,
// which names a workspace path of up to api.SandboxFileLinkMaxPathBytes, and
// maxPreviewBytes a preview token's, which carries user data of up to
// api.SandboxPreviewUserDataMaxBytes. A preview token must fit a cookie.
const (
	maxBytes        = 1024
	maxFileBytes    = 2048
	maxPreviewBytes = 2048
)

// ErrToken is a token that is malformed, forged, for another format or key,
// or expired. The data plane answers it like an absent route.
var ErrToken = errors.New("sandboxtoken: invalid sandbox token")

// Claims is what a token grants: data-plane calls on one session. A token
// minted once the session is placed also names its node and instance, which
// the data plane routes by without reading the control plane, and the plan's
// command caps, which it applies.
type Claims struct {
	SandboxID  string    `json:"s"`
	AccountID  string    `json:"a"`
	TenantID   string    `json:"t,omitempty"`
	NodeID     string    `json:"n,omitempty"`
	InstanceID string    `json:"v,omitempty"`
	IssuedAt   time.Time `json:"i"`
	ExpiresAt  time.Time `json:"x"`
	// ExecTimeoutMaxMillis and ExecOutputMaxBytes bound one command.
	ExecTimeoutMaxMillis int64 `json:"et,omitempty"`
	ExecOutputMaxBytes   int64 `json:"eo,omitempty"`
	// WorkspaceMaxBytes bounds what one workspace archive unpacks
	// (SandboxWorkspaceArchiveMaxMB).
	WorkspaceMaxBytes int64 `json:"wb,omitempty"`
	// KeepAwakeMaxMillis bounds a keep_awake command, and 0 refuses one;
	// HourMillicentsMax prices the session's running hour for its spend limit
	// (ADR-20261227143703 amendment 1).
	KeepAwakeMaxMillis int64 `json:"ka,omitempty"`
	HourMillicentsMax  int64 `json:"hc,omitempty"`
}

// Placed reports whether the token routes to a booted session.
func (c Claims) Placed() bool { return c.NodeID != "" && c.InstanceID != "" }

// PublicKey is one verification key and the ID tokens name it by.
type PublicKey struct {
	ID  string
	Key ed25519.PublicKey
}

// KeyID names a public key: the first 8 bytes of its SHA-256.
func KeyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return encoding.EncodeToString(sum[:8])
}

// Issuer signs tokens. apid alone holds one.
type Issuer struct {
	priv ed25519.PrivateKey
	pub  PublicKey
}

// NewIssuer derives the signing key from secret, apid's session key.
func NewIssuer(secret []byte) (*Issuer, error) {
	if len(secret) < 32 {
		return nil, errors.New("sandboxtoken: signing secret must be at least 32 bytes")
	}
	seed, err := hkdf.Key(sha256.New, secret, nil, keyInfo, ed25519.SeedSize)
	if err != nil {
		return nil, err
	}
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)
	return &Issuer{priv: priv, pub: PublicKey{ID: KeyID(pub), Key: pub}}, nil
}

// PublicKey is the key that verifies this issuer's tokens.
func (i *Issuer) PublicKey() PublicKey { return i.pub }

// Sign returns the token for c.
func (i *Issuer) Sign(c Claims) (string, error) { return i.sign(prefix, c) }

// PreviewClaims is what a preview token grants: HTTP requests to one exposed
// port of one session, through its preview host. Nothing else.
type PreviewClaims struct {
	SandboxID string    `json:"s"`
	AccountID string    `json:"a"`
	Port      int       `json:"p"`
	IssuedAt  time.Time `json:"i"`
	ExpiresAt time.Time `json:"x"`
	// Mode is PreviewModeView or PreviewModeControl (ADR-20261128180713
	// §1); empty, from a token minted before modes, is control. The gateway
	// tells the guest with the PreviewModeHeader.
	Mode string `json:"m,omitempty"`
	// UserData is the account's own JSON object about who the token was
	// minted for (ADR-20261223210000 §1), printable ASCII. The gateway hands
	// it to the guest in the PreviewUserDataHeader.
	UserData string `json:"u,omitempty"`
}

// Preview token modes, and the header the gateway names a request's mode
// in for the guest.
const (
	PreviewModeView    = "view"
	PreviewModeControl = "control"
	PreviewModeHeader  = "Gregale-Preview-Mode"
	// PreviewUserDataHeader carries a preview token's UserData to the guest.
	PreviewUserDataHeader = "Gregale-Preview-User-Data"
)

// EffectiveMode is c's mode: view only when the token says so.
func (c PreviewClaims) EffectiveMode() string {
	if c.Mode == PreviewModeView {
		return PreviewModeView
	}
	return PreviewModeControl
}

// ErrPreviewTokenTooLong: a preview token's user data would make it longer
// than VerifyPreview accepts.
var ErrPreviewTokenTooLong = errors.New("sandboxtoken: the preview token is too long")

// SignPreview returns the preview token for c, or ErrPreviewTokenTooLong.
func (i *Issuer) SignPreview(c PreviewClaims) (string, error) {
	// Without HTML escaping, which would turn each <, > and & of the user
	// data into six bytes.
	var body bytes.Buffer
	enc := json.NewEncoder(&body)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(c); err != nil {
		return "", err
	}
	token := i.signBody(previewPrefix, bytes.TrimSuffix(body.Bytes(), []byte("\n")))
	if len(token) > maxPreviewBytes {
		return "", ErrPreviewTokenTooLong
	}
	return token, nil
}

// FileClaims is what a file link grants: reading (or, with Write, writing)
// one workspace path of one session through the data plane's
// files:download (files:upload) route. Nothing else. It names no
// placement: the gateway asks apid where the session runs on each use, so a
// link outlives a pause.
type FileClaims struct {
	SandboxID string    `json:"s"`
	AccountID string    `json:"a"`
	Path      string    `json:"p"`
	Write     bool      `json:"w,omitempty"`
	IssuedAt  time.Time `json:"i"`
	ExpiresAt time.Time `json:"x"`
}

// ErrFileTokenTooLong: a file link's token would be longer than VerifyFile
// accepts, as a path of escaped characters can make it within
// api.SandboxFileLinkMaxPathBytes. Refusing it at signing means no link is
// handed out that can never work.
var ErrFileTokenTooLong = errors.New("sandboxtoken: the file link's token is too long")

// SignFile returns the file link token for c, or ErrFileTokenTooLong.
func (i *Issuer) SignFile(c FileClaims) (string, error) {
	token, err := i.sign(filePrefix, c)
	if err == nil && len(token) > maxFileBytes {
		return "", ErrFileTokenTooLong
	}
	return token, err
}

// SnapshotClaims grants reading one immutable workspace archive. Its token
// format is deliberately separate from session, preview, and file tokens.
type SnapshotClaims struct {
	SnapshotID string    `json:"s"`
	AccountID  string    `json:"a"`
	ExpiresAt  time.Time `json:"x"`
}

const snapshotPrefix = "sbxa1"

func (i *Issuer) SignSnapshot(c SnapshotClaims) (string, error) {
	return i.sign(snapshotPrefix, c)
}

func (v *Verifier) VerifySnapshot(token string, now time.Time) (SnapshotClaims, error) {
	var c SnapshotClaims
	if v.verify(snapshotPrefix, token, &c) != nil || c.SnapshotID == "" || c.AccountID == "" || !now.Before(c.ExpiresAt) {
		return SnapshotClaims{}, ErrToken
	}
	return c, nil
}

func (i *Issuer) sign(format string, claims any) (string, error) {
	body, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	return i.signBody(format, body), nil
}

func (i *Issuer) signBody(format string, body []byte) string {
	signed := format + "." + i.pub.ID + "." + encoding.EncodeToString(body)
	return signed + "." + encoding.EncodeToString(ed25519.Sign(i.priv, []byte(signed)))
}

// Verifier checks tokens against the public keys it was given, which
// SetKeys replaces as apid's keys rotate. The zero value accepts nothing.
type Verifier struct {
	keys atomic.Pointer[map[string]ed25519.PublicKey]
}

// NewVerifier returns a verifier for keys.
func NewVerifier(keys ...PublicKey) *Verifier {
	v := &Verifier{}
	v.SetKeys(keys)
	return v
}

// SetKeys replaces the verification keys. A key whose ID does not match its
// bytes is dropped.
func (v *Verifier) SetKeys(keys []PublicKey) {
	m := make(map[string]ed25519.PublicKey, len(keys))
	for _, k := range keys {
		if len(k.Key) == ed25519.PublicKeySize && k.ID == KeyID(k.Key) {
			m[k.ID] = k.Key
		}
	}
	v.keys.Store(&m)
}

// Ready reports whether the verifier holds a key.
func (v *Verifier) Ready() bool {
	m := v.keys.Load()
	return m != nil && len(*m) > 0
}

// Verify checks a token's signature and expiry at now and returns what it
// grants.
func (v *Verifier) Verify(token string, now time.Time) (Claims, error) {
	var c Claims
	if v.verify(prefix, token, &c) != nil || c.SandboxID == "" || c.AccountID == "" || !now.Before(c.ExpiresAt) {
		return Claims{}, ErrToken
	}
	return c, nil
}

// VerifyPreview checks a preview token's signature and expiry at now and
// returns what it grants.
func (v *Verifier) VerifyPreview(token string, now time.Time) (PreviewClaims, error) {
	var c PreviewClaims
	if len(token) > maxPreviewBytes || v.verifyAny(previewPrefix, token, &c) != nil || c.SandboxID == "" || c.AccountID == "" || c.Port < 1 || c.Port > 65535 ||
		!now.Before(c.ExpiresAt) {
		return PreviewClaims{}, ErrToken
	}
	return c, nil
}

// VerifyFile checks a file link token's signature and expiry at now and
// returns what it grants.
func (v *Verifier) VerifyFile(token string, now time.Time) (FileClaims, error) {
	var c FileClaims
	if len(token) > maxFileBytes || v.verifyAny(filePrefix, token, &c) != nil || c.SandboxID == "" || c.AccountID == "" ||
		c.Path == "" || !now.Before(c.ExpiresAt) {
		return FileClaims{}, ErrToken
	}
	return c, nil
}

func (v *Verifier) verify(format, token string, claims any) error {
	if len(token) > maxBytes {
		return ErrToken
	}
	return v.verifyAny(format, token, claims)
}

// verifyAny is verify without the length bound, which each caller applies.
func (v *Verifier) verifyAny(format, token string, claims any) error {
	if len(token) > maxFileBytes {
		return ErrToken
	}
	parts := strings.Split(token, ".")
	if len(parts) != 4 || parts[0] != format {
		return ErrToken
	}
	m := v.keys.Load()
	if m == nil {
		return ErrToken
	}
	pub, ok := (*m)[parts[1]]
	if !ok {
		return ErrToken
	}
	sig, err := encoding.DecodeString(parts[3])
	if err != nil || !ed25519.Verify(pub, []byte(parts[0]+"."+parts[1]+"."+parts[2]), sig) {
		return ErrToken
	}
	body, err := encoding.DecodeString(parts[2])
	if err != nil || json.Unmarshal(body, claims) != nil {
		return ErrToken
	}
	return nil
}

// encoding decodes strictly, so a token has one spelling: unused bits in a
// final character are refused instead of ignored.
var encoding = base64.RawURLEncoding.Strict()
