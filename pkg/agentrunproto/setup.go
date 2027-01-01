package agentrunproto

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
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

// InputFileSums returns the SHA-256 of each of the named files that an input
// image's archive holds. It reads the archive within the checkout's limits,
// and writes nothing.
func InputFileSums(image io.Reader, c Checkout, names []string) (map[string]string, error) {
	header := make([]byte, InputHeaderBytes)
	if _, err := io.ReadFull(image, header); err != nil {
		return nil, fmt.Errorf("agentrunproto: read input header: %w", err)
	}
	size, sum, ok, err := ReadInputHeader(bytes.NewReader(header))
	if err != nil {
		return nil, err
	}
	if !ok || size != c.Bytes || hex.EncodeToString(sum[:]) != c.SHA256 {
		return nil, ErrInputDrive
	}
	gz, err := gzip.NewReader(io.LimitReader(image, size))
	if err != nil {
		return nil, fmt.Errorf("agentrunproto: checkout is not gzip: %w", err)
	}
	defer func() { _ = gz.Close() }()
	out := map[string]string{}
	tr := tar.NewReader(io.LimitReader(gz, c.MaxExtractedBytes+int64(c.MaxEntries)*1024))
	for range c.MaxEntries {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("agentrunproto: read checkout: %w", err)
		}
		name, ok := checkoutPath(hdr.Name)
		if !ok || hdr.Typeflag != tar.TypeReg || !slices.Contains(names, name) {
			continue
		}
		h := sha256.New()
		if _, err := io.CopyN(h, tr, hdr.Size); err != nil {
			return nil, fmt.Errorf("agentrunproto: read %s: %w", name, err)
		}
		out[name] = hex.EncodeToString(h.Sum(nil))
	}
	return out, nil
}
