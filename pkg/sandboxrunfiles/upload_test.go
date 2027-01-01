package sandboxrunfiles_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxrunfiles"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

// adr: 20261215080439 amendment 9 — two runs that start with the same new
// files: the second waits for the first one's upload, or sends the files
// again, whole, when that one never finishes.
func TestUploadWaitsForAnotherOne(t *testing.T) {
	for name, tc := range map[string]struct {
		finishes bool
		uploads  int
	}{"the other finishes": {true, 1}, "the other never does": {false, 2}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var bodies [][]byte
			answer := func(w http.ResponseWriter, status int, v any) {
				w.WriteHeader(status)
				_ = json.NewEncoder(w).Encode(v)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					if len(bodies) == 0 || !tc.finishes {
						answer(w, http.StatusNotFound, api.Problem{Status: http.StatusNotFound, Code: api.CodeSandboxSnapshotNotFound})
						return
					}
				} else {
					body, err := io.ReadAll(r.Body)
					if err != nil {
						t.Error(err)
					}
					bodies = append(bodies, body)
					if len(bodies) == 1 {
						answer(w, http.StatusConflict, api.Problem{Status: http.StatusConflict, Code: api.CodeSandboxNotReady})
						return
					}
				}
				sum := sha256.Sum256(bodies[0])
				answer(w, http.StatusOK, api.SandboxSnapshot{ID: "snap-1", Bytes: int64(len(bodies[0])), SHA256: hex.EncodeToString(sum[:])})
			}))
			defer srv.Close()
			data := []byte("id\n1\n")
			snap, err := sandboxrunfiles.Upload(t.Context(), api.NewClient(srv.URL, "key"), []workspacearchive.File{{Name: "orders.csv", Size: int64(len(data)),
				Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }}})
			if err != nil || snap.ID != "snap-1" || len(bodies) != tc.uploads || !bytes.Equal(bodies[0], bodies[len(bodies)-1]) {
				t.Errorf("%+v, %v after %d uploads", snap, err, len(bodies))
			}
		})
	}
}
