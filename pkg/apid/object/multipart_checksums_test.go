package object

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

func multipartTestDigest(body string) string {
	digest := sha256.Sum256([]byte(body))
	return base64.StdEncoding.EncodeToString(digest[:])
}

func TestControlMultipartChecksumCapability(t *testing.T) {
	u := state.ObjectMultipartUpload{ID: "upload", Key: "video", SizeBytes: 3, PartSizeBytes: 3, PartCount: 1, State: state.ObjectMultipartActive, ExpiresAt: time.Now().Add(time.Hour)}
	u.Checksum.Policy = objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}
	want := multipartTestDigest("abc")
	for _, test := range []struct {
		name string
		body string
		ok   bool
	}{
		{"missing", `{}`, false},
		{"malformed", `{"checksum_sha256":"d=c"}`, false},
		{"valid", fmt.Sprintf(`{"checksum_sha256":%q}`, want), true},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(test.body))
			r.SetPathValue("part", "1")
			part, ok := prepareObjectMultipartPartSign(httptest.NewRecorder(), r, u)
			if ok != test.ok {
				t.Fatalf("eligible = %v, want %v", ok, test.ok)
			}
			if !ok {
				return
			}
			if part.Checksum.Value != want || part.SizeBytes != 3 {
				t.Fatalf("part = %+v", part)
			}
			signed, err := objectstorage.PresignPublicMultipartPart(t.Context(), "https://s3.example.test", "us-east-1", "assets", "access", "secret", objectstorage.SignRequest{Method: http.MethodPut, Key: u.Key, SizeBytes: &part.SizeBytes, ExpiresIn: 60}, state.ObjectURLMultipartPart{UploadID: u.ID, PartNumber: part.PartNumber, ChecksumSHA256: part.Checksum.Value}, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			signedURL, err := url.Parse(signed.URL)
			if err != nil {
				t.Fatal(err)
			}
			if signed.Headers["X-Amz-Checksum-Sha256"] != want || !strings.Contains(";"+signedURL.Query().Get("X-Amz-SignedHeaders")+";", ";x-amz-checksum-sha256;") {
				t.Fatal("part checksum was not signed")
			}
		})
	}
}

func TestControlMultipartChecksumMatchesProviderPart(t *testing.T) {
	want := multipartTestDigest("abc")
	for _, test := range []struct {
		name, checksum, etag string
		size                 int64
		wantErr              error
	}{
		{"matched", want, `"stored"`, 3, nil},
		{"same length different bytes", multipartTestDigest("xyz"), `"stored"`, 3, errMultipartChecksumMismatch},
		{"missing checksum", "", `"stored"`, 3, objectstorage.ErrUnavailable},
		{"different ETag", want, `"previous"`, 3, errMultipartChecksumMismatch},
		{"wrong size", want, `"stored"`, 4, errMultipartChecksumMismatch},
	} {
		t.Run(test.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Query().Get("uploadId") != "provider-upload" {
					t.Error("unexpected native part request", r.Method, r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/xml")
				_, _ = fmt.Fprintf(w, `<ListPartsResult><IsTruncated>false</IsTruncated><ChecksumAlgorithm>SHA256</ChecksumAlgorithm><ChecksumType>COMPOSITE</ChecksumType><Part><PartNumber>1</PartNumber><ETag>%s</ETag><Size>%d</Size><ChecksumSHA256>%s</ChecksumSHA256></Part></ListPartsResult>`, test.etag, test.size, test.checksum)
			}))
			defer upstream.Close()
			store, registry, bucket, _ := receiptRecoverySettlementFixture(t, upstream.URL, false)
			service := Service{Host: receiptRecoveryHost{store: store, registry: registry}}
			backend, err := registry.Default(bucket.Region)
			if err != nil {
				t.Fatal(err)
			}
			u := state.ObjectMultipartUpload{Key: "video", SizeBytes: 3, PartSizeBytes: 3, PartCount: 1, ProviderUploadID: "provider-upload"}
			u.Checksum.Policy = objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}
			parts := []api.ObjectMultipartCompletedPart{{PartNumber: 1, ETag: `"stored"`, ChecksumSHA256: want}}
			snapshot, err := service.verifyControlMultipartParts(t.Context(), bucket, u, backend.Provider, parts)
			if test.wantErr != nil {
				if !errors.Is(err, test.wantErr) {
					t.Fatalf("got %v, want %v", err, test.wantErr)
				}
				return
			}
			if err != nil || !snapshot.Complete() || len(snapshot.Parts) != 1 || snapshot.Parts[0].Value != want {
				t.Fatalf("got snapshot %+v, err %v", snapshot, err)
			}
		})
	}
}
