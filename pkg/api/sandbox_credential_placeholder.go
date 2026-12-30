package api

import (
	"crypto/rand"
	"encoding/base32"
	"fmt"
	"strings"
)

var placeholderEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewSandboxCredentialPlaceholder is gregale_ph_ and 32 lowercase base32
// characters: 160 random bits.
func NewSandboxCredentialPlaceholder() (string, error) {
	var b [20]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("draw a credential placeholder: %w", err)
	}
	return SandboxCredentialPlaceholderPrefix + strings.ToLower(placeholderEncoding.EncodeToString(b[:])), nil
}
