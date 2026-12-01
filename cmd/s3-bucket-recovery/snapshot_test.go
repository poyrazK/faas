package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

type s3RoundTrip func(*http.Request) (*http.Response, error)

func (fn s3RoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

type fixtureObject struct {
	body    []byte
	headers http.Header
}

func fixtureStore(t *testing.T, objects map[string]fixtureObject, requireEncryption bool) store {
	t.Helper()
	pass := func(body []byte, headers http.Header) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: headers, ContentLength: int64(len(body)), Body: io.NopCloser(bytes.NewReader(body))}, nil
	}
	client := s3.New(s3.Options{
		BaseEndpoint: aws.String("https://fixture.example"),
		Region:       "us-east-1", UsePathStyle: true, RetryMaxAttempts: 1,
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		Credentials:                credentials.NewStaticCredentialsProvider("example", "example", ""),
		HTTPClient: &http.Client{Transport: s3RoundTrip(func(r *http.Request) (*http.Response, error) {
			key := strings.TrimPrefix(r.URL.Path, "/bucket/")
			switch {
			case r.URL.Query().Get("list-type") == "2":
				var listing strings.Builder
				listing.WriteString("<ListBucketResult><IsTruncated>false</IsTruncated><EncodingType>url</EncodingType>")
				for key, object := range objects {
					fmt.Fprintf(&listing, "<Contents><Key>%s</Key><ETag>&quot;object&quot;</ETag><Size>%d</Size><LastModified>2026-11-26T00:00:00Z</LastModified></Contents>", url.QueryEscape(key), len(object.body))
				}
				listing.WriteString("</ListBucketResult>")
				return pass([]byte(listing.String()), http.Header{})
			case r.Method == http.MethodGet:
				object, ok := objects[key]
				if !ok {
					t.Fatalf("missing fixture object %q", key)
				}
				if match := r.Header.Get("If-Match"); match != "" && match != object.headers.Get("ETag") {
					t.Fatalf("GET If-Match %q", match)
				}
				headers := object.headers.Clone()
				headers.Set("Content-Length", fmt.Sprint(len(object.body)))
				return pass(object.body, headers)
			case r.Method == http.MethodPut:
				if r.Header.Get("If-None-Match") != "*" {
					t.Fatal("snapshot and restore writes must be create-only")
				}
				if requireEncryption && r.Header.Get("X-Amz-Server-Side-Encryption") != "AES256" {
					t.Fatal("vault write must use SSE")
				}
				if _, exists := objects[key]; exists {
					body := "<Error><Code>PreconditionFailed</Code></Error>"
					return &http.Response{StatusCode: 412, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
				}
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Fatal(err)
				}
				if requireEncryption && (r.Header.Get("X-Amz-Sdk-Checksum-Algorithm") != "SHA256" ||
					r.Header.Get("X-Amz-Checksum-Sha256") != digest(body)) {
					t.Fatal("vault write must include a matching SHA-256 checksum")
				}
				objects[key] = fixtureObject{body, r.Header.Clone()}
				return pass(nil, http.Header{})
			default:
				t.Fatalf("unexpected request %s %s", r.Method, r.URL)
				return nil, nil
			}
		})},
	})
	return store{bucket: "bucket", Client: client}
}

func TestSnapshotRestoreChecksBytesAndMetadata(t *testing.T) {
	const key = "folder/Résumé + issue.txt"
	const id = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	original := []byte("test data")
	headers := make(http.Header)
	headers.Set("ETag", `"object"`)
	headers.Set("Content-Type", "text/plain")
	headers.Set("X-Amz-Meta-Test", "keep")
	source := fixtureStore(t, map[string]fixtureObject{key: {original, headers}}, false)
	vaultObjects := make(map[string]fixtureObject)
	vault := fixtureStore(t, vaultObjects, true)
	targetObjects := make(map[string]fixtureObject)
	destination := fixtureStore(t, targetObjects, false)
	bound := limits{objects: 2, bytes: 10}
	if files, size, err := backup(t.Context(), source, vault, id, bound); err != nil || files != 1 || size != 9 {
		t.Fatalf("backup: files=%d bytes=%d error=%v", files, size, err)
	}
	if files, size, err := restore(t.Context(), vault, destination, id, bound); err != nil || files != 1 || size != 9 {
		t.Fatalf("restore: files=%d bytes=%d error=%v", files, size, err)
	}
	if _, _, err := restore(t.Context(), vault, destination, id, bound); err != nil {
		t.Fatalf("retry verified restore: %v", err)
	}
	if got := targetObjects[key]; !bytes.Equal(got.body, original) || got.headers.Get("X-Amz-Meta-Test") != "keep" {
		t.Fatalf("restore lost bytes or metadata: %+v", got)
	}

	stored := vaultObjects[snapshotObjectKey(id, key)]
	stored.body = []byte("bad bytes")
	vaultObjects[snapshotObjectKey(id, key)] = stored
	if _, _, err := restore(t.Context(), vault, destination, id, bound); err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("expected corrupt snapshot rejection, got %v", err)
	}
}

func TestSnapshotLimitsLeaveNoManifest(t *testing.T) {
	source := fixtureStore(t, map[string]fixtureObject{"large": {[]byte("too long"), nil}}, false)
	vaultObjects := make(map[string]fixtureObject)
	vault := fixtureStore(t, vaultObjects, true)
	if _, _, err := backup(t.Context(), source, vault, "ABCDEFGHIJKLMNOPQRSTUVWXYZ", limits{objects: 1, bytes: 1}); err == nil {
		t.Fatal("backup accepted an inventory over its byte limit")
	}
	if len(vaultObjects) != 0 {
		t.Fatal("backup wrote to the vault before completing admission")
	}
}
