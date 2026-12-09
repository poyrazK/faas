package repairpatch

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

const maxPublicationFiles = 32
const maxPublicationContent = 256 << 10
const maxPublicationJSON = 448 << 10

// Change holds only the Git blob and mode needed to recreate a changed entry.
// A nil Content deletes the entry. An empty string is an empty blob.
type Change struct {
	Path      string  `json:"path"`
	Mode      string  `json:"mode"`
	Content   *string `json:"content,omitempty"`
	Additions int     `json:"additions"`
	Deletions int     `json:"deletions"`
}

func ReadChanges(raw []byte, digest string) ([]Change, error) {
	invalid := errors.New("invalid repair publication artifact")
	sum := sha256.Sum256(raw)
	if len(raw) > maxPublicationJSON || digest != hex.EncodeToString(sum[:]) {
		return nil, invalid
	}
	var changes []Change
	if !utf8.Valid(raw) || json.Unmarshal(raw, &changes) != nil || !validChanges(changes) {
		return nil, invalid
	}
	return changes, nil
}

func ReadProposal(raw []byte, digest string) (string, error) {
	request := api.PromotionRepairPatchRequest{Patch: string(raw)}
	sum := sha256.Sum256(raw)
	if !request.Valid() || digest != hex.EncodeToString(sum[:]) {
		return "", errors.New("invalid repair proposal artifact")
	}
	return request.Patch, nil
}

func validChanges(changes []Change) bool {
	if len(changes) == 0 || len(changes) > maxPublicationFiles {
		return false
	}
	seen := make(map[string]bool, len(changes))
	size := 0
	for _, change := range changes {
		if len(change.Path) > 1024 || strings.ContainsRune(change.Path, '\\') || strings.ContainsFunc(change.Path, unicode.IsControl) ||
			seen[change.Path] || (change.Mode != "100644" && change.Mode != "100755") ||
			change.Additions < 0 || change.Deletions < 0 {
			return false
		}
		for _, part := range strings.Split(change.Path, "/") {
			if part == "" || part == "." || part == ".." || strings.EqualFold(part, ".git") {
				return false
			}
		}
		seen[change.Path] = true
		if change.Content != nil {
			blob, err := base64.StdEncoding.Strict().DecodeString(*change.Content)
			size += len(blob)
			if err != nil || size > maxPublicationContent {
				return false
			}
		}
	}
	return true
}
