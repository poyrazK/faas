package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestBucketDownloadSigningRecoversLostBatch(t *testing.T) {
	for _, tc := range []struct {
		name     string
		supports bool
		mixed    bool
	}{
		{name: "replays exactly the original request", supports: true},
		{name: "older server plan", supports: false},
		{name: "old replica after response loss", supports: true, mixed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var original atomic.Pointer[[]byte]
			var attempts atomic.Int32
			expires := time.Now().UTC().Truncate(time.Second).Add(time.Minute)
			want := api.ObjectDownloadSignedPart{
				PartNumber: 1,
				Signed:     api.ObjectSignedRequest{URL: "https://s3.test/assets/object", Method: http.MethodGet, ExpiresAt: expires},
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				switch attempts.Add(1) {
				case 1:
					original.Store(&body)
					var req api.ObjectDownloadPartBatchRequest
					if err := json.Unmarshal(body, &req); err != nil {
						t.Error(err)
					}
					token, err := base64.RawURLEncoding.DecodeString(req.RecoveryToken)
					if err != nil || tc.supports && len(token) != 32 || !tc.supports && len(token) != 0 {
						t.Error("unexpected recovery token for advertised server support")
					}
					conn, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					_ = conn.Close()
				case 2:
					if !bytes.Equal(body, *original.Load()) {
						t.Error("lost response triggered a different signing request")
					}
					if tc.mixed {
						api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, "object_storage_invalid", "Invalid", "Unknown field."))
						return
					}
					_ = json.NewEncoder(w).Encode(api.ObjectDownloadPartBatch{Parts: []api.ObjectDownloadSignedPart{want}})
				default:
					t.Error("unexpected additional signing request")
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer srv.Close()

			client := api.NewClient(srv.URL, "fixture")
			plan := bucketDownloadPlan{ETag: `"selected"`, proofs: &bucketDownloadProofCache{
				expires: expires, proofs: []string{"part-proof"}, batchRecovery: tc.supports,
			}}
			batch, _, err := plan.signPartBatch(t.Context(), client, bucketTransferOptions{app: "app", bucket: "bucket", key: "object"},
				[]bucketDownloadWorkPart{{part: api.ObjectMultipartDownloadPart{PartNumber: 1}}})
			if !tc.supports {
				if err == nil || attempts.Load() != 1 {
					t.Fatalf("legacy attempt got %d requests and error %v", attempts.Load(), err)
				}
				return
			}
			if attempts.Load() != 2 {
				t.Fatalf("made %d requests, want 2", attempts.Load())
			}
			if tc.mixed {
				if err == nil || bucketDownloadPlanUnavailable(err) {
					t.Fatalf("old replica enabled fallback after an uncertain commit: %v", err)
				}
				return
			}
			if err != nil || len(batch.Parts) != 1 || batch.Parts[0].Signed.URL != want.Signed.URL || !batch.Parts[0].Signed.ExpiresAt.Equal(expires) {
				t.Fatalf("recovering the lost response failed: %v", err)
			}
		})
	}
}
