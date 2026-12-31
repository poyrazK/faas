package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// runFileTransport answers Run file requests and records how long each content
// transfer was allowed to take.
type runFileTransport struct {
	id, digest string
	data       []byte
	budgets    map[string]time.Duration
}

func (f *runFileTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, "/content") {
		f.budgets[r.Method] = 0
		if deadline, ok := r.Context().Deadline(); ok {
			f.budgets[r.Method] = time.Until(deadline)
		}
		if r.Method == http.MethodGet {
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, ContentLength: int64(len(f.data)), Body: io.NopCloser(bytes.NewReader(f.data)), Request: r}, nil
		}
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			return nil, err
		}
	}
	body, err := json.Marshal(ExecutionFileResponse{ID: f.id, Status: "ready", SizeBytes: int64(len(f.data)), SHA256: f.digest})
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, ContentLength: int64(len(body)), Body: io.NopCloser(bytes.NewReader(body)), Request: r}, nil
}

func TestExecutionFileTransfersOutlastTheServerBudget(t *testing.T) {
	const id = "12345678-1234-4234-8234-123456789abc"
	data := []byte("run file")
	hash := sha256.Sum256(data)
	digest := "sha256:" + hex.EncodeToString(hash[:])
	const base, token = "http://faas.test", "fixture-token"
	for _, tc := range []struct {
		name     string
		client   *Client
		min, max time.Duration
	}{
		{"default client", NewClient(base, token), ExecutionFileUploadTimeout, executionFileClientTimeout},
		{"caller's shorter timeout", NewClientWithRequestTimeout(base, token, 10*time.Second), 0, 10 * time.Second},
		{"caller's own 30 seconds", NewClientWithRequestTimeout(base, token, DefaultClientTimeout), 0, DefaultClientTimeout},
		{"caller's longer timeout", NewClientWithRequestTimeout(base, token, 10*time.Minute), 9 * time.Minute, 10 * time.Minute},
		{"deploy timeout", NewClientWithDeployTimeout(base, token, 5*time.Minute), 4 * time.Minute, 5 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := &runFileTransport{id: id, digest: digest, data: data, budgets: map[string]time.Duration{}}
			tc.client.http.Transport = wire
			if tc.client.deployHTTP != nil {
				tc.client.deployHTTP.Transport = wire
			}
			before := tc.client.http.Timeout
			if _, err := tc.client.UploadExecutionFile(context.Background(), id, bytes.NewReader(data), int64(len(data)), digest); err != nil {
				t.Fatal(err)
			}
			if _, err := tc.client.DownloadExecutionFile(context.Background(), id, io.Discard); err != nil {
				t.Fatal(err)
			}
			for _, method := range []string{http.MethodPut, http.MethodGet} {
				if got := wire.budgets[method]; got <= tc.min || got > tc.max {
					t.Errorf("%s content budget = %s, want over %s and at most %s", method, got, tc.min, tc.max)
				}
			}
			if tc.client.http.Timeout != before {
				t.Errorf("shared client timeout changed from %s to %s", before, tc.client.http.Timeout)
			}
		})
	}
}

func TestExecutionFileDefaultTransportWaitsForSlowAnswers(t *testing.T) {
	client := NewClient("http://faas.test", "").executionFileHTTP()
	wrapped, ok := client.Transport.(agentReasonTransport)
	if !ok {
		t.Fatalf("transport = %T", client.Transport)
	}
	base, ok := wrapped.next.(*http.Transport)
	if !ok || base.ResponseHeaderTimeout != executionFileClientTimeout {
		t.Fatalf("header wait does not cover the transfer: %+v", wrapped.next)
	}
}
