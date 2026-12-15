//go:build linux

package main

// adr: 20261206150000 — the guest exchanges a request's ticket for a
// fetch-mode credential over the instance's vsock and keeps nothing.

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func fakeConsumerCredentialHost(t *testing.T, answer string) *runtimeConfigRequest {
	t.Helper()
	previous := dialRuntimeConfigHost
	t.Cleanup(func() { dialRuntimeConfigHost = previous })
	seen := &runtimeConfigRequest{}
	dialRuntimeConfigHost = func() (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer func() { _ = server.Close() }()
			body, err := readRuntimeConfigFrame(server)
			if err != nil || json.Unmarshal(body, seen) != nil {
				return
			}
			_ = writeRuntimeConfigFrame(server, []byte(answer))
		}()
		return client, nil
	}
	return seen
}

func consumerCredentialRequest(path, ticket string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "http://169.254.169.254"+path, nil)
	if ticket != "" {
		req.Header.Set(consumerCredentialTicketHeader, ticket)
	}
	rec := httptest.NewRecorder()
	consumerCredentialHandler(rec, req)
	return rec
}

func TestConsumerCredentialHandlerRedeemsTicket(t *testing.T) {
	seen := fakeConsumerCredentialHost(t, `{"credential":"sk_live_x"}`)
	rec := consumerCredentialRequest("/v1/consumer-credentials/sdk_key", "tkt")
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body)
	}
	var got struct{ Name, Value string }
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Name != "sdk_key" || got.Value != "sk_live_x" {
		t.Fatalf("body = %s", rec.Body)
	}
	if seen.Kind != "consumer_credential" || seen.Ticket != "tkt" || seen.CredentialName != "sdk_key" {
		t.Fatalf("vsock request = %+v", seen)
	}
}

func TestConsumerCredentialHandlerRefusals(t *testing.T) {
	fakeConsumerCredentialHost(t, `{"error":"ticket_invalid"}`)
	if rec := consumerCredentialRequest("/v1/consumer-credentials/sdk_key", "stale"); rec.Code != http.StatusForbidden {
		t.Fatalf("invalid ticket = %d", rec.Code)
	}
	fakeConsumerCredentialHost(t, `{"error":"consumer_credential_unavailable"}`)
	if rec := consumerCredentialRequest("/v1/consumer-credentials/sdk_key", "tkt"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unavailable = %d", rec.Code)
	}
	for name, path := range map[string]string{
		"bad name":      "/v1/consumer-credentials/Bad-Name",
		"reserved name": "/v1/consumer-credentials/ticket",
		"nested path":   "/v1/consumer-credentials/a/b",
		"query":         "/v1/consumer-credentials/sdk_key?x=1",
	} {
		if rec := consumerCredentialRequest(path, "tkt"); rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d", name, rec.Code)
		}
	}
	if rec := consumerCredentialRequest("/v1/consumer-credentials/sdk_key", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("no ticket = %d", rec.Code)
	}
}
