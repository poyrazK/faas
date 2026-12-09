//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Fetch-mode consumer credentials (ADR-20261206150000 §5). A request to a
// fetch field's app carries Gregale-Credential-Ticket instead of the value.
// The workload exchanges it here, on the metadata address, while the request
// is in flight:
//
//	GET /v1/consumer-credentials/NAME   with header Gregale-Credential-Ticket
//
// guest-init forwards the ticket and the name over the instance's vsock;
// vmmd checks the ticket was issued to this instance for that field and
// returns the value. guest-init keeps nothing.
const (
	consumerCredentialsPathPrefix  = "/v1/consumer-credentials/"
	consumerCredentialTicketHeader = "Gregale-Credential-Ticket"
)

// consumerCredentialNamePattern mirrors api.ValidConsumerCredentialName;
// guest-init keeps it local to preserve the one-way package dependency.
var consumerCredentialNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

func consumerCredentialHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeRuntimeConfigError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	name := strings.TrimPrefix(r.URL.Path, consumerCredentialsPathPrefix)
	ticket := r.Header.Get(consumerCredentialTicketHeader)
	if !consumerCredentialNamePattern.MatchString(name) || name == "ticket" || r.URL.RawQuery != "" ||
		ticket == "" || len(ticket) > 64 || len(r.Header.Values(consumerCredentialTicketHeader)) != 1 {
		writeRuntimeConfigError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	value, err := fetchConsumerCredential(ticket, name)
	if err != nil {
		var remote *runtimeConfigResponseError
		switch {
		case errors.As(err, &remote) && (remote.code == "ticket_invalid" || remote.code == "invalid_request"):
			writeRuntimeConfigError(w, http.StatusForbidden, "ticket_invalid")
		default:
			writeRuntimeConfigError(w, http.StatusServiceUnavailable, "consumer_credential_unavailable")
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}{name, value})
}

func fetchConsumerCredential(ticket, name string) (string, error) {
	conn, err := dialRuntimeConfigHost()
	if err != nil {
		return "", err
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	body, err := json.Marshal(runtimeConfigRequest{Kind: "consumer_credential", Ticket: ticket, CredentialName: name})
	if err != nil {
		return "", err
	}
	if err := writeRuntimeConfigFrame(conn, body); err != nil {
		return "", err
	}
	frame, err := readRuntimeConfigFrame(conn)
	if err != nil {
		return "", err
	}
	var response runtimeConfigResponse
	if err := json.Unmarshal(frame, &response); err != nil {
		return "", err
	}
	if response.Error != "" {
		return "", &runtimeConfigResponseError{code: response.Error}
	}
	if response.Credential == nil || *response.Credential == "" {
		return "", errors.New("consumer credential response carried no value")
	}
	return *response.Credential, nil
}
