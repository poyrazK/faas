//go:build linux

package main

import (
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// A prefix run's task reads its run-scoped S3 credential through the AWS
// container credentials protocol (ADR-20261211103408 amendment 3). botocore
// and the AWS CLI fetch that document only from loopback or AWS's own hosts,
// so schedd points AWS_CONTAINER_CREDENTIALS_FULL_URI at this loopback route
// and names the public URL in GREGALE_INPUT_CREDENTIALS_URL. The route adds
// nothing: it forwards the caller's Authorization header (the attempt's
// capability, already in the task's environment) and relays apid's answer,
// so the task can do nothing through it that it could not do directly.

const (
	jobTaskCredentialsTimeout  = 10 * time.Second
	jobTaskCredentialsMaxBytes = 16 << 10
)

type jobTaskCredentials struct {
	upstream string
	client   *http.Client
}

// jobTaskCredentialsUpstream returns the task's public credential URL from
// env, "" when the job is not a prefix run's task. Only https is accepted.
func jobTaskCredentialsUpstream(env map[string]string) (string, error) {
	raw := env[api.JobPrefixTaskCredentialsURLEnv]
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return "", fmt.Errorf("%s is not an https URL", api.JobPrefixTaskCredentialsURLEnv)
	}
	return u.String(), nil
}

// startJobTaskCredentialsProxy serves the loopback credential route for a
// prefix run's task and does nothing for any other job.
func startJobTaskCredentialsProxy(env map[string]string, log *slog.Logger) error {
	upstream, err := jobTaskCredentialsUpstream(env)
	if err != nil || upstream == "" {
		return err
	}
	ln, err := net.Listen("tcp4", workloadIdentityListenAddr)
	if err != nil {
		return fmt.Errorf("job task credentials listen: %w", err)
	}
	mux := http.NewServeMux()
	mux.Handle(api.JobPrefixTaskCredentialsPath, &jobTaskCredentials{upstream: upstream,
		client: &http.Client{Timeout: jobTaskCredentialsTimeout}})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 5 * time.Second,
		WriteTimeout: jobTaskCredentialsTimeout + 2*time.Second}
	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Warn("job task credentials proxy stopped", "err", err)
		}
	}()
	log.Info("job task credentials proxy started", "endpoint", api.JobPrefixTaskCredentialsEndpoint)
	return nil
}

func (c *jobTaskCredentials) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeIdentityGuestError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, c.upstream, nil)
	if err != nil {
		writeIdentityGuestError(w, http.StatusServiceUnavailable, "credentials_unavailable")
		return
	}
	if auth := r.Header.Get("Authorization"); auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		writeIdentityGuestError(w, http.StatusServiceUnavailable, "credentials_unavailable")
		return
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, jobTaskCredentialsMaxBytes))
	if err != nil {
		writeIdentityGuestError(w, http.StatusServiceUnavailable, "credentials_unavailable")
		return
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(body)
}
