//go:build linux

package main

import (
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"

	"github.com/onebox-faas/faas/pkg/api"
)

var (
	emailSubmissionOnce    sync.Once
	emailSubmissionStarted bool
)

// StampEmailSubmissionEnv starts private SMTP submission the first time a
// workload's environment carries a keyless email binding (GREGALE_EMAIL_URL,
// https only) and stamps GREGALE_SMTP_URL after customer values. Without a
// binding nothing listens on 587, so an app's own use of the port is
// unaffected.
func StampEmailSubmissionEnv(env []string) []string {
	emailURL := ""
	for _, kv := range env {
		if value, ok := strings.CutPrefix(kv, api.CustomerEmailURLEnv+"="); ok {
			emailURL = strings.TrimRight(value, "/")
		}
	}
	if !strings.HasPrefix(emailURL, "https://") {
		return env
	}
	emailSubmissionOnce.Do(func() {
		emailSubmissionStarted = startEmailSubmission(emailURL, slog.Default())
	})
	if !emailSubmissionStarted {
		return env
	}
	return append(env, "GREGALE_SMTP_URL="+EmailSubmissionURL)
}

func startEmailSubmission(emailURL string, log *slog.Logger) bool {
	ln, err := net.Listen("tcp4", emailSubmissionListenAddr)
	if err != nil {
		log.Warn("email submission unavailable", "err", err)
		return false
	}
	submitter := &emailAPISubmitter{
		url:        emailURL,
		token:      emailSubmissionToken,
		client:     &http.Client{Timeout: emailSubmissionTimeout, Transport: http.DefaultTransport.(*http.Transport).Clone()},
		generation: restoreGeneration.current,
		gen:        restoreGeneration.current(),
	}
	// The server lives as long as the VM, not as long as the workload or
	// task whose environment started it.
	go serveEmailSubmission(ln, submitter.submit, log)
	log.Info("email submission started", "endpoint", EmailSubmissionURL)
	return true
}

func emailSubmissionToken(audience string) (string, error) {
	response, err := fetchWorkloadIdentity(audience)
	return response.AccessToken, err
}
