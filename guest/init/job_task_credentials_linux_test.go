//go:build linux

package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestJobTaskCredentialsUpstream(t *testing.T) {
	for _, tc := range []struct {
		name    string
		env     map[string]string
		want    string
		wantErr bool
	}{
		{name: "ordinary job", env: map[string]string{}},
		{name: "prefix task", env: map[string]string{api.JobPrefixTaskCredentialsURLEnv: "https://api.example.test/v1/runtime/job-runs/r/tasks/0/object-credentials"},
			want: "https://api.example.test/v1/runtime/job-runs/r/tasks/0/object-credentials"},
		{name: "plain http", env: map[string]string{api.JobPrefixTaskCredentialsURLEnv: "http://api.example.test/x"}, wantErr: true},
		{name: "no host", env: map[string]string{api.JobPrefixTaskCredentialsURLEnv: "https:///x"}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := jobTaskCredentialsUpstream(tc.env)
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Fatalf("got %q, %v; want %q, error %v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestJobTaskCredentialsForwardsCapability(t *testing.T) {
	const credential = `{"AccessKeyId":"AK","SecretAccessKey":"SK","Token":"T","Expiration":"2030-01-01T00:00:00Z"}`
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "cap-1" {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"code":"forbidden"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(credential))
	}))
	defer upstream.Close()
	proxy := &jobTaskCredentials{upstream: upstream.URL, client: upstream.Client()}
	for _, tc := range []struct {
		name   string
		method string
		auth   string
		status int
		body   string
	}{
		{name: "credential", method: http.MethodGet, auth: "cap-1", status: http.StatusOK, body: credential},
		{name: "refusal passes through", method: http.MethodGet, auth: "wrong", status: http.StatusForbidden, body: `{"code":"forbidden"}`},
		{name: "method", method: http.MethodPost, auth: "cap-1", status: http.StatusMethodNotAllowed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, api.JobPrefixTaskCredentialsPath, nil)
			req.Header.Set("Authorization", tc.auth)
			rec := httptest.NewRecorder()
			proxy.ServeHTTP(rec, req)
			if rec.Code != tc.status || tc.body != "" && rec.Body.String() != tc.body {
				t.Fatalf("got %d %s, want %d %s", rec.Code, rec.Body, tc.status, tc.body)
			}
		})
	}
	proxy.upstream = "https://127.0.0.1:1/unreachable"
	rec := httptest.NewRecorder()
	proxy.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, api.JobPrefixTaskCredentialsPath, nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unreachable upstream answered %d, want 503", rec.Code)
	}
}
