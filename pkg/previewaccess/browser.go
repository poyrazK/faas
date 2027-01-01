package previewaccess

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	AccessPath = "/.well-known/gregale/preview-browser"
	CookieName = "__Host-gregale-preview"
	// CommentsPath is where reviewers comment on a preview, and
	// CommentCookieName holds their link (ADR-20270101170000).
	CommentsPath      = "/.well-known/gregale/preview-comments"
	CommentCookieName = "__Host-gregale-comment"
)

// BrowserCheckGrantTTL is the validity window for CI browser-check access.
const BrowserCheckGrantTTL = 20 * time.Minute

func NewToken() string {
	var secret [32]byte
	_, _ = rand.Read(secret[:])
	return hex.EncodeToString(secret[:])
}

func TokenDigest(token string) string {
	var secret [32]byte
	if len(token) != hex.EncodedLen(len(secret)) {
		return ""
	}
	if _, err := hex.Decode(secret[:], []byte(token)); err != nil {
		return ""
	}
	digest := sha256.Sum256(secret[:])
	return hex.EncodeToString(digest[:])
}

// Browser access can satisfy the platform's key or password gate. Network,
// consumer, tenant and application-level access rules still apply.
func SupportsAppGate(requireAuthn bool, publicAuthMode string) bool {
	switch publicAuthMode {
	case api.AppPublicAuthModeBearer, api.AppPublicAuthModeBasic:
		return true
	case api.AppPublicAuthModeOpen:
		return requireAuthn
	default:
		return false
	}
}
