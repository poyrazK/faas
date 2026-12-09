package object

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

type downloadBatchRecovery struct {
	store state.ObjectDownloadURLRecoveryStore
	key   state.ObjectDownloadBatchKey
	aead  cipher.AEAD
}

func (s *Service) downloadBatchRecovery(r *http.Request, bucket state.ObjectBucket, in api.ObjectDownloadPartBatchRequest) (*downloadBatchRecovery, error) {
	if in.RecoveryToken == "" {
		return nil, nil
	}
	store, ok := s.Host.Store().(state.ObjectDownloadURLRecoveryStore)
	if !ok {
		return nil, objectstorage.ErrUnsupported
	}
	id, token, err := parseObjectDownloadBatchToken(r, bucket, in.RecoveryToken)
	if err != nil {
		return nil, err
	}
	in.RecoveryToken = ""
	request, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	fingerprint := downloadBatchDigest(token, "request", request)
	// The caller supplies the secret again on replay. Replicas can open the
	// receipt without the HMAC key that signed the original plan proofs.
	encryptionKey := downloadBatchDigest(token, "encryption", nil)
	block, err := aes.NewCipher(encryptionKey[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return &downloadBatchRecovery{
		store: store, aead: aead,
		key: state.ObjectDownloadBatchKey{ObjectDownloadBatchID: id, Fingerprint: fingerprint},
	}, nil
}

func parseObjectDownloadBatchToken(r *http.Request, bucket state.ObjectBucket, encoded string) (state.ObjectDownloadBatchID, []byte, error) {
	token, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || len(token) != 32 {
		return state.ObjectDownloadBatchID{}, nil, objectstorage.ErrInvalid
	}
	principal, ok := httpkit.PrincipalFrom(r)
	if !ok {
		return state.ObjectDownloadBatchID{}, nil, objectstorage.ErrInvalid
	}
	caller := [3]string{bucket.ID, principal.Acct.ID, ""}
	if principal.Key != nil {
		caller[2] = principal.Key.ID
	}
	scope, err := json.Marshal(caller)
	if err != nil {
		return state.ObjectDownloadBatchID{}, nil, err
	}
	return state.ObjectDownloadBatchID{
		AccountID: bucket.AccountID, BucketID: bucket.ID, ID: downloadBatchDigest(token, "id", scope),
	}, token, nil
}

func downloadBatchDigest(token []byte, label string, value []byte) (sum [32]byte) {
	mac := hmac.New(sha256.New, token)
	_, _ = mac.Write([]byte("gregale/object-download-batch/v1/" + label + "\x00"))
	_, _ = mac.Write(value)
	copy(sum[:], mac.Sum(nil))
	return sum
}

func (r *downloadBatchRecovery) associatedData(index int) []byte {
	data := make([]byte, 0, 65)
	data = append(data, r.key.ID[:]...)
	data = append(data, r.key.Fingerprint[:]...)
	return append(data, byte(index))
}

func (r *downloadBatchRecovery) seal(parts []api.ObjectDownloadSignedPart) ([][]byte, error) {
	out := make([][]byte, 0, len(parts))
	for i, part := range parts {
		body, err := json.Marshal(part)
		if err != nil {
			return nil, err
		}
		out = append(out, r.aead.Seal(nil, nil, body, r.associatedData(i))) //nolint:gosec // G407: NewGCMWithRandomNonce generates and prepends the nonce.
	}
	return out, nil
}

func (r *downloadBatchRecovery) open(sealed [][]byte) (api.ObjectDownloadPartBatch, error) {
	out := api.ObjectDownloadPartBatch{Parts: make([]api.ObjectDownloadSignedPart, 0, len(sealed))}
	for i, part := range sealed {
		body, err := r.aead.Open(nil, nil, part, r.associatedData(i))
		if err != nil {
			return api.ObjectDownloadPartBatch{}, objectstorage.ErrUnavailable
		}
		var grant api.ObjectDownloadSignedPart
		if err := json.Unmarshal(body, &grant); err != nil {
			return api.ObjectDownloadPartBatch{}, objectstorage.ErrUnavailable
		}
		if !time.Now().Before(grant.Signed.ExpiresAt) {
			return api.ObjectDownloadPartBatch{}, state.ErrObjectDownloadBatchGone
		}
		out.Parts = append(out.Parts, grant)
	}
	return out, nil
}

func (s *Service) writeRecoveredDownloadBatch(w http.ResponseWriter, recovery *downloadBatchRecovery, sealed [][]byte) {
	out, err := recovery.open(sealed)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}
