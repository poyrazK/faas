package fcvm

// Browser profile keys (ADR-20261128180713 §2). A profile holds login
// cookies, so each save is sealed like a crash capture: crashcrypt with a
// key of its own, sealed to the fleet recipient so any vmmd with the fleet
// identity opens it wherever the profile's next session runs. A node
// without the fleet identity neither saves nor loads profiles; opening by
// reference through secretd is a follow-up.

import (
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/crashcrypt"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// ErrNoBrowserProfileKey: this node has no fleet identity to seal or open
// a browser profile with. A profile is refused rather than stored or read
// in plaintext.
var ErrNoBrowserProfileKey = errors.New("fcvm: no fleet identity for browser profiles")

// browserProfileKeyID binds a sealed key to its save.
func browserProfileKeyID(saveID string) string { return "browser_profile:" + saveID }

// SealBrowserProfileKey returns a new key for one profile save and the key
// sealed to the fleet recipient.
func (m *Manager) SealBrowserProfileKey(saveID string) (*agekey.Identity, []byte, error) {
	if saveID == "" {
		return nil, nil, errors.New("fcvm: a browser profile key needs its save id")
	}
	// Sealed to the fleet recipient, never to the runtime domain's capture
	// recipient: only secretd opens that, and profile keys have no secretd
	// opener yet, so OpenBrowserProfileKey could not open them.
	recipient, err := secretbox.CurrentRecipient(m.hostIdentities)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrNoBrowserProfileKey, err)
	}
	return crashcrypt.NewKey(recipient, browserProfileKeyID(saveID))
}

// OpenBrowserProfileKey opens one save's sealed key with the fleet
// identity.
func (m *Manager) OpenBrowserProfileKey(saveID string, sealed []byte) (*agekey.Identity, error) {
	if len(m.hostIdentities) == 0 {
		return nil, ErrNoBrowserProfileKey
	}
	return crashcrypt.OpenKey(m.hostIdentities, browserProfileKeyID(saveID), sealed)
}
