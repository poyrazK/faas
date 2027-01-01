package agentrunproto

import (
	"encoding/hex"
	"strings"
)

// A run's setup image holds what the agent's `setup` command created, such as
// node_modules (ADR-20261231150500 §5). It is a read-only drive after the
// input drive, and guest-init lays it under the checkout and the harness's
// home.
const (
	SetupDrive = 3
	// SetupRepo and SetupHome are its two folders.
	SetupRepo = "repo"
	SetupHome = "home"
)

// SetupImageKey is the storage key of an account's setup image under its
// content key, a hex SHA-256.
func SetupImageKey(accountID, key string) string {
	return "agent-setups/" + accountID + "/" + key + ".ext4"
}

// ValidSetupImageKey reports whether key names one of the account's setup
// images and nothing else, so a start frame can attach neither another
// artifact nor another account's setup.
func ValidSetupImageKey(key, accountID string) bool {
	if accountID == "" || strings.Contains(accountID, "/") {
		return false
	}
	rest, ok := strings.CutPrefix(key, "agent-setups/"+accountID+"/")
	digest, isImage := strings.CutSuffix(rest, ".ext4")
	raw, err := hex.DecodeString(digest)
	return ok && isImage && err == nil && len(raw) == 32 && digest == strings.ToLower(digest)
}

// ValidSetupKey reports whether key fits the request: one of the account's
// setup images when the run has a setup, and none when it has not.
func (r Request) ValidSetupKey(key, accountID string) bool {
	if !r.Setup {
		return key == ""
	}
	return ValidSetupImageKey(key, accountID)
}
