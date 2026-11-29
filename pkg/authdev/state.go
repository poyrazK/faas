// Package authdev is a local emulator of a Gregale Auth app for `gregale auth
// dev` (ADR-20261129091127). It serves the Auth app's hosted pages and the
// part of the GoTrue and /authz/v1 APIs that the pages and @gregale/auth use,
// signs production-shaped ES256 tokens, prints the messages a real app would
// send, and keeps its state in one JSON file.
package authdev

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// stateVersion is bumped when the file's shape changes incompatibly; an
// older file is replaced rather than misread.
const stateVersion = 1

type user struct {
	ID               string         `json:"id"`
	Email            string         `json:"email,omitempty"`
	Phone            string         `json:"phone,omitempty"`
	PasswordHash     string         `json:"password_hash,omitempty"`
	EmailConfirmedAt *time.Time     `json:"email_confirmed_at,omitempty"`
	PhoneConfirmedAt *time.Time     `json:"phone_confirmed_at,omitempty"`
	CreatedAt        time.Time      `json:"created_at"`
	UpdatedAt        time.Time      `json:"updated_at"`
	LastSignInAt     *time.Time     `json:"last_sign_in_at,omitempty"`
	UserMetadata     map[string]any `json:"user_metadata,omitempty"`
	Factors          []*factor      `json:"factors,omitempty"`
	// PendingEmail waits for its confirmation link (PUT /user).
	PendingEmail string `json:"pending_email,omitempty"`
}

type factor struct {
	ID           string    `json:"id"`
	FriendlyName string    `json:"friendly_name,omitempty"`
	Secret       string    `json:"secret"`
	Status       string    `json:"status"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type amr struct {
	Method    string `json:"method"`
	Timestamp int64  `json:"timestamp"`
}

type session struct {
	ID      string `json:"id"`
	UserID  string `json:"user_id"`
	AAL     string `json:"aal"`
	AMR     []amr  `json:"amr"`
	Refresh string `json:"refresh"`
	// PrevRefresh stays good until PrevUntil, as GoTrue's reuse interval
	// lets two tabs or a retry refresh with one token.
	PrevRefresh string    `json:"prev_refresh,omitempty"`
	PrevUntil   time.Time `json:"prev_until,omitempty"`
	OrgID       string    `json:"org_id,omitempty"`
	UserAgent   string    `json:"user_agent,omitempty"`
	IP          string    `json:"ip,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	SignedInAt  time.Time `json:"signed_in_at"`
	LastActive  time.Time `json:"last_active"`
}

type org struct {
	ID          string            `json:"id"`
	Slug        string            `json:"slug"`
	Name        string            `json:"name"`
	MFARequired bool              `json:"mfa_required"`
	CreatedAt   time.Time         `json:"created_at"`
	Members     map[string]member `json:"members"`
}

type member struct {
	Role     string    `json:"role"`
	JoinedAt time.Time `json:"joined_at"`
}

type invitation struct {
	ID        string    `json:"id"`
	OrgID     string    `json:"org_id"`
	Email     string    `json:"email"`
	Role      string    `json:"role"`
	Token     string    `json:"token"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// sentCode is a code or link token the emulator "sent": a sign-in code, a magic,
// confirmation, recovery or email-change link.
type sentCode struct {
	UserID    string    `json:"user_id"`
	Kind      string    `json:"kind"`
	Code      string    `json:"code"`
	Address   string    `json:"address"`
	ExpiresAt time.Time `json:"expires_at"`
}

type challenge struct {
	FactorID  string    `json:"factor_id"`
	ExpiresAt time.Time `json:"expires_at"`
}

type state struct {
	Version     int                    `json:"version"`
	KeyID       string                 `json:"key_id"`
	Key         string                 `json:"key"`
	Users       map[string]*user       `json:"users"`
	Sessions    map[string]*session    `json:"sessions"`
	Orgs        map[string]*org        `json:"orgs"`
	Invitations map[string]*invitation `json:"invitations"`
	// OTPs are keyed by the link token; codes are found by address.
	OTPs       map[string]*sentCode  `json:"otps"`
	Challenges map[string]*challenge `json:"challenges"`

	signer *ecdsa.PrivateKey
}

func newState() (*state, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return &state{
		Version: stateVersion, KeyID: strings.ToUpper(randomHex(4)), Key: base64.StdEncoding.EncodeToString(der),
		Users: map[string]*user{}, Sessions: map[string]*session{}, Orgs: map[string]*org{}, Invitations: map[string]*invitation{},
		OTPs: map[string]*sentCode{}, Challenges: map[string]*challenge{}, signer: key,
	}, nil
}

// loadState reads path, or starts empty when it is missing, from an older
// version, or reset is set.
func loadState(path string, reset bool) (*state, error) {
	if path == "" || reset {
		return newState()
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return newState()
	}
	if err != nil {
		return nil, err
	}
	var st state
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, fmt.Errorf("read %s: %w (start over with --reset)", path, err)
	}
	if st.Version != stateVersion {
		return newState()
	}
	der, err := base64.StdEncoding.DecodeString(st.Key)
	if err != nil {
		return nil, fmt.Errorf("read %s: signing key: %w", path, err)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	signer, ok := parsed.(*ecdsa.PrivateKey)
	if err != nil || !ok {
		return nil, fmt.Errorf("read %s: signing key is not P-256 (start over with --reset)", path)
	}
	st.signer = signer
	for _, m := range []bool{st.Users == nil, st.Sessions == nil, st.Orgs == nil, st.Invitations == nil, st.OTPs == nil, st.Challenges == nil} {
		if m {
			return nil, fmt.Errorf("read %s: incomplete state (start over with --reset)", path)
		}
	}
	return &st, nil
}

// save writes the state through a temporary file, readable only by the
// owner: it holds password hashes, refresh tokens and the signing key.
func (st *state) save(path string) error {
	if path == "" {
		return nil
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// newUUID returns a random version-4 UUID.
func newUUID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}
