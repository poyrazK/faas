package main_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// Interpose on CLI traffic for this rehearsal only. The catalog cap selects
// multipart on a small fixture. Writes and reads still go to the real service.
type backupRehearsalTransport struct {
	next                                    http.RoundTripper
	catalogURL, bucket, singlePUTKey        string
	dropAcknowledgment, dropped             bool
	singlePUTAttempts, multipartCompletions int
}

func (t *backupRehearsalTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// The provider URL may use a physical bucket name or virtual host addressing.
	single := req.Method == http.MethodPut && strings.HasSuffix(req.URL.Path, "/"+t.singlePUTKey) &&
		req.Header.Get("If-None-Match") == "*" && req.URL.Query().Get("uploadId") == ""
	if single {
		t.singlePUTAttempts++
	}
	resp, err := t.next.RoundTrip(req)
	if err != nil || resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return resp, err
	}
	if req.Method == http.MethodGet && req.URL.String() == t.catalogURL {
		return t.capCatalog(resp)
	}
	if req.Method == http.MethodPost &&
		strings.HasPrefix(req.URL.String(), t.catalogURL+"/"+t.bucket+"/multipart-uploads/") &&
		strings.HasSuffix(req.URL.Path, "/complete") {
		t.multipartCompletions++
	}
	if single && t.dropAcknowledgment && !t.dropped && resp.Header.Get("ETag") != "" {
		t.dropped = true
		_ = resp.Body.Close()
		return nil, errors.New("staging rehearsal discarded a successful signed PUT response")
	}
	return resp, nil
}

func (t *backupRehearsalTransport) capCatalog(resp *http.Response) (*http.Response, error) {
	defer resp.Body.Close()
	var catalog api.ObjectBucketList
	decoder := json.NewDecoder(io.LimitReader(resp.Body, 4<<20))
	if err := decoder.Decode(&catalog); err != nil || decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("invalid staging bucket catalog")
	}
	for _, bucket := range catalog.Items {
		if bucket.ID == t.bucket {
			catalog.MaxSinglePutBytes = min(catalog.MaxSinglePutBytes, rehearsalPutLimit)
			data, err := json.Marshal(catalog)
			if err != nil {
				return nil, err
			}
			changed := *resp
			changed.Header = resp.Header.Clone()
			changed.Header.Set("Content-Length", strconv.Itoa(len(data)))
			changed.ContentLength = int64(len(data))
			changed.Body = io.NopCloser(bytes.NewReader(data))
			return &changed, nil
		}
	}
	return nil, errors.New("replacement bucket disappeared from the staging catalog")
}

type rehearsalRoundTripFunc func(*http.Request) (*http.Response, error)

func (f rehearsalRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestBackupRehearsalTransportScopesCatalogAndAcknowledgment(t *testing.T) {
	const catalogURL = "https://staging.example.test/v1/apps/target/buckets"
	const bucket = "replacement"
	const single = "gregale-backup-rehearsal/run/a-gzip.json"
	catalog, err := json.Marshal(api.ObjectBucketList{MaxSinglePutBytes: 100 << 20, Items: []api.ObjectBucket{{ID: bucket}}})
	if err != nil {
		t.Fatal(err)
	}
	writes := 0
	transport := &backupRehearsalTransport{
		catalogURL: catalogURL, bucket: bucket, singlePUTKey: single, dropAcknowledgment: true,
		next: rehearsalRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			h := http.Header{}
			switch r.Method {
			case http.MethodPut:
				writes++
				h.Set("ETag", `"saved"`)
			}
			return &http.Response{StatusCode: http.StatusOK, Header: h, Body: io.NopCloser(bytes.NewReader(catalog))}, nil
		}),
	}
	for _, tc := range []struct {
		address string
		want    int64
	}{
		{catalogURL, rehearsalPutLimit}, {"https://staging.example.test/v1/apps/source/buckets", 100 << 20},
	} {
		resp, err := transport.RoundTrip(httptest.NewRequest(http.MethodGet, tc.address, nil))
		if err != nil {
			t.Fatal(err)
		}
		var got api.ObjectBucketList
		err = json.NewDecoder(resp.Body).Decode(&got)
		_ = resp.Body.Close()
		if err != nil || got.MaxSinglePutBytes != tc.want {
			t.Fatalf("catalog cap = %d, want %d (%v)", got.MaxSinglePutBytes, tc.want, err)
		}
	}
	put := func(path string) error {
		req := httptest.NewRequest(http.MethodPut, "https://s3-staging.example.test"+path, nil)
		req.Header.Set("If-None-Match", "*")
		resp, err := transport.RoundTrip(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		return err
	}
	if err := put("/replacement/other/run/a-gzip.json"); err != nil || transport.dropped {
		t.Fatal("rehearsal interrupted an unrelated write")
	}
	if err := put("/physical-bucket/" + single); err == nil || !transport.dropped || writes != 2 {
		t.Fatal("rehearsal did not drop the planned acknowledgment after the PUT")
	}
	if err := put("/" + single); err != nil || transport.singlePUTAttempts != 2 {
		t.Fatal("rehearsal discarded a second acknowledgment or failed to count a replay")
	}
	for _, path := range []string{
		"https://staging.example.test/v1/apps/source/buckets/replacement/multipart-uploads/session/complete",
		catalogURL + "/" + bucket + "/multipart-uploads/session/complete",
	} {
		resp, err := transport.RoundTrip(httptest.NewRequest(http.MethodPost, path, nil))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	}
	if transport.multipartCompletions != 1 {
		t.Fatal("rehearsal counted a completion outside the replacement bucket")
	}
}
