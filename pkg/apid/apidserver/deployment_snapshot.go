package apidserver

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Keep database transaction IDs private. Replicas with the same session key
// can resume a walk. A snapshot is a filter, never an authorization grant.
func (s *server) deploymentSnapshotCipher() (cipher.AEAD, error) {
	secret := s.sessions.BindingKey()
	if len(secret) == 0 {
		return nil, errors.New("missing deployment snapshot key")
	}
	key, err := hkdf.Key(sha256.New, secret, nil, "gregale/deployment-history/v1", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// Take one cut before scanning, including when account visibility requires
// several native reads. Echo the identical token even on the terminal page.
func (s *server) deploymentHistory(w http.ResponseWriter, r *http.Request, accountID, appID, filterBinding string) (state.DeploymentHistoryStore, string, bool) {
	history, _ := s.store.(state.DeploymentHistoryStore)
	token := r.URL.Query().Get("snapshot")
	if token == "" {
		return history, "", true
	}
	invalid := func() (state.DeploymentHistoryStore, string, bool) {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid deployment snapshot", "Restart deployment history with snapshot=start"))
		return nil, "", false
	}
	unavailable := func() (state.DeploymentHistoryStore, string, bool) {
		api.WriteProblem(w, api.ErrCapacity("could not pin deployment history"))
		return nil, "", false
	}
	store, ok := s.store.(state.DeploymentSnapshotStore)
	if !ok || history == nil {
		if token == "start" {
			return history, "", true // old store adapter
		}
		return invalid()
	}
	aead, err := s.deploymentSnapshotCipher()
	if err != nil {
		return unavailable()
	}
	binding := []byte(accountID + "\x00" + appID)
	// Keep legacy bindings and prevent resuming with a different selection.
	if filterBinding != "" {
		binding = append(binding, 0)
		binding = append(binding, filterBinding...)
	}
	var raw string
	if token != "start" {
		encoded, ok := strings.CutPrefix(token, "ds1.")
		if !ok || len(token) > api.MaxDeploymentSnapshotBytes {
			return invalid()
		}
		buf, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
		if err != nil || base64.RawURLEncoding.EncodeToString(buf) != encoded {
			return invalid()
		}
		plain, err := aead.Open(nil, nil, buf, binding)
		if err != nil || len(plain) == 0 {
			return invalid()
		}
		raw, err = decodeDeploymentCut(plain)
		if err != nil {
			return invalid()
		}
	}
	reader, cut, err := store.DeploymentHistorySnapshot(r.Context(), raw)
	if err != nil || reader == nil || cut == "" || (raw != "" && raw != cut) {
		return unavailable()
	}
	if token == "start" {
		plain, err := encodeDeploymentCut(cut, aead.Overhead())
		if errors.Is(err, errDeploymentCut) {
			// A busy cluster's in-flight list can exceed the token bound even
			// compressed. Serve live history without a token, as an old store
			// adapter does, rather than failing the first page; clients
			// already accept a missing first token and walk unpinned.
			return history, "", true
		}
		if err != nil {
			return unavailable()
		}
		token = "ds1." + base64.RawURLEncoding.EncodeToString(aead.Seal(nil, nil, plain, binding)) //nolint:gosec // G407: NewGCMWithRandomNonce generates and prepends a fresh nonce.
	}
	return reader, token, true
}
