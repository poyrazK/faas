package api

import (
	"crypto/sha256"
	"encoding/hex"
	"time"
)

// SubjectHash is how a platform tenant's end user travels outside the
// gateway (ADR-20261209093623 slice 3): lowercase hex SHA-256 of the JWT's
// sub claim. apid stores only an HMAC of it under a per-account key.
func SubjectHash(subject string) string {
	sum := sha256.Sum256([]byte(subject))
	return hex.EncodeToString(sum[:])
}

// ValidSubjectHash reports whether h is a SubjectHash: 64 lowercase hex
// characters.
func ValidSubjectHash(h string) bool {
	if len(h) != 2*sha256.Size {
		return false
	}
	for i := 0; i < len(h); i++ {
		if c := h[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Customer360UserHashQuery is the GET /v1/account/customers/{id} query key
// that selects one end user by SubjectHash, so a raw sub never travels in a
// URL.
const Customer360UserHashQuery = "user_hash"

// Customer360User is one end user's use of the customer's apps in the
// period. Users are known only by digest; the response never names them.
type Customer360User struct {
	Requests   int64                `json:"requests"`
	Errors     int64                `json:"errors"`
	LastSeenAt *time.Time           `json:"last_seen_at,omitempty"`
	Apps       []Customer360UserApp `json:"apps"`
}

// Customer360UserApp is one end user's use of one app.
type Customer360UserApp struct {
	AppID      string    `json:"app_id"`
	AppName    string    `json:"app_name,omitempty"`
	Requests   int64     `json:"requests"`
	Errors     int64     `json:"errors"`
	LastSeenAt time.Time `json:"last_seen_at"`
}
