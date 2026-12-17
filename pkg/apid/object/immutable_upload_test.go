package object

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestVerifiedBackupBodyRequiresExactDigestAndSize(t *testing.T) {
	const content = "PGDMPtest"
	sum := sha256.Sum256([]byte(content))
	for _, tc := range []struct {
		body   string
		sum    hash.Hash
		digest string
		valid  bool
	}{
		{content, sha256.New(), hex.EncodeToString(sum[:]), true},
		{content + "extra", sha256.New(), hex.EncodeToString(sum[:]), false},
		{"PGDMPfake", sha256.New(), hex.EncodeToString(sum[:]), false},
	} {
		reader := &verifiedBackupBody{body: strings.NewReader(tc.body), digest: tc.digest, remaining: int64(len(content)), sum: tc.sum}
		got, err := io.ReadAll(reader)
		if tc.valid && (err != nil || string(got) != content || !reader.verified.Load()) {
			t.Fatalf("valid object: %q %v", got, err)
		}
		if !tc.valid && (!errors.Is(err, errBackupIntegrity) || len(got) >= len(content) || reader.verified.Load()) {
			t.Fatalf("invalid object was streamed completely: %q %v", got, err)
		}
	}
}

func TestManagedBackupUsesLocalGatewayWithOriginalSignature(t *testing.T) {
	const endpoint = "https://s3.example.test:8443"
	const archive = "PGDMPtest"
	for _, method := range []string{http.MethodPut, http.MethodGet} {
		t.Run(method, func(t *testing.T) {
			size := int64(len(archive))
			sign := objectstorage.SignRequest{Method: method, Key: "postgres-backups/a%2F b.dump", ExpiresIn: 300}
			var body io.Reader
			if method == http.MethodPut {
				sign.SizeBytes, sign.IfNoneMatch = &size, "*"
				body = strings.NewReader(archive)
			}
			signed, err := objectstorage.PresignPublicObject(t.Context(), endpoint, "us-east-1", "backups", "fixture-access", "fixture-secret", sign, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			public, err := url.Parse(signed.URL)
			if err != nil {
				t.Fatal(err)
			}
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Host != public.Host || r.URL.RequestURI() != public.RequestURI() || r.Method != method {
					t.Errorf("signed request changed: %s %s%s", r.Method, r.Host, r.URL.RequestURI())
				}
				if r.Header.Get("Accept-Encoding") != "identity" {
					t.Error("expected identity encoding")
				}
				if method == http.MethodPut {
					payload, err := io.ReadAll(r.Body)
					if err != nil || string(payload) != archive || r.ContentLength != size || r.Header.Get("If-None-Match") != "*" {
						t.Errorf("incorrect conditional archive PUT: %q, length %d, error %v", payload, r.ContentLength, err)
					}
				}
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(gateway.Close)
			var svc Service
			if err := svc.SetBackupGatewayAddress(gateway.Listener.Addr().String()); err != nil {
				t.Fatal(err)
			}
			response, err := svc.sendBackupObjectRequest(t.Context(), signed, sign.SizeBytes, body)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusOK {
				t.Fatalf("backup gateway status = %d", response.StatusCode)
			}
		})
	}
}

func TestBackupGatewayRequiresLoopbackAddress(t *testing.T) {
	var svc Service
	for _, addr := range []string{"s3.example.test:8084", "192.0.2.1:8084", "127.0.0.1:0", "http://127.0.0.1:8084"} {
		if err := svc.SetBackupGatewayAddress(addr); !errors.Is(err, objectstorage.ErrConfiguration) {
			t.Errorf("accepted backup gateway address %q: %v", addr, err)
		}
	}
	if err := svc.SetBackupGatewayAddress("[::1]:8084"); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetBackupGatewayAddress(""); err != nil || svc.backupGateway.IsValid() {
		t.Fatalf("could not clear backup gateway: %v", err)
	}
}

type immutableBackupTestHost struct {
	*storageControlHost
	recipient *agekey.Recipient
}

func (h immutableBackupTestHost) StorageCredentialRecipients() ([]*agekey.Recipient, string, error) {
	return []*agekey.Recipient{h.recipient}, "fixture", nil
}

func TestImmutableBackupChecksExistingArchiveBeforeConsumingUpload(t *testing.T) {
	const archive = "PGDMPfixture"
	sum := sha256.Sum256([]byte(archive))
	digest := hex.EncodeToString(sum[:])
	for _, tc := range []struct {
		name      string
		status    int
		stored    string
		wantPut   bool
		wantError error
	}{
		{name: "already committed", status: http.StatusOK, stored: archive},
		{name: "absent", status: http.StatusNotFound, wantPut: true},
		{name: "checksum mismatch", status: http.StatusOK, stored: "PGDMPwrongXX", wantError: errBackupIntegrity},
		{name: "read unavailable", status: http.StatusServiceUnavailable, wantError: objectstorage.ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case http.MethodGet:
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.stored)
				case http.MethodPut:
					if !tc.wantPut {
						t.Error("unexpected replay of an archive upload")
					}
					got, err := io.ReadAll(r.Body)
					if err != nil || string(got) != archive || r.Header.Get("If-None-Match") != "*" {
						t.Errorf("invalid conditional PUT body %q: %v", got, err)
					}
					w.WriteHeader(http.StatusOK)
				default:
					t.Errorf("unexpected request: %s", r.Method)
					w.WriteHeader(http.StatusMethodNotAllowed)
				}
			}))
			t.Cleanup(gateway.Close)
			svc, host, _, _, bucket := newStorageControlFixture(t, state.NewMemStore(), gateway.URL)
			identity, err := agekey.GenerateClassicIdentity()
			if err != nil {
				t.Fatal(err)
			}
			svc.Host = immutableBackupTestHost{host, identity.Recipient()}
			if err := svc.SetBackupGatewayAddress(gateway.Listener.Addr().String()); err != nil {
				t.Fatal(err)
			}
			body := strings.NewReader(archive)
			opened := false
			err = svc.PutImmutableBackupObject(t.Context(), bucket, "postgres-backups/db/archive.dump", "application/octet-stream", digest, int64(len(archive)), func() (io.ReadCloser, error) {
				opened = true
				return io.NopCloser(body), nil
			})
			if !errors.Is(err, tc.wantError) {
				t.Fatalf("archive upload error = %v, want %v", err, tc.wantError)
			}
			if consumed := body.Len() == 0; consumed != tc.wantPut {
				t.Fatalf("archive stream consumed = %t, want %t", consumed, tc.wantPut)
			}
			if opened != tc.wantPut {
				t.Fatalf("archive source opened = %t, want %t", opened, tc.wantPut)
			}
		})
	}
}
