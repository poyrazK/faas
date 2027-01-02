package outbound

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
)

// SandboxSelfService passes a session's actions on itself to apid
// (ADR-20270101160500 §5). apid decides: it verifies the assertion vmmd
// signed for the session, which goes from host to host and never into the
// guest, and reads what the session may do.
type SandboxSelfService struct {
	apid *ApidAgentTools
}

// NewSandboxSelfService returns the service for apid at base, under
// NewApidAgentTools's rules for the address.
func NewSandboxSelfService(base string) (*SandboxSelfService, error) {
	client, err := NewApidAgentTools(base)
	if err != nil {
		return nil, err
	}
	return &SandboxSelfService{apid: client}, nil
}

const (
	sandboxSelfRequestMax = 4 << 10
	sandboxSelfReplyMax   = 64 << 10
)

func (s *SandboxSelfService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	principal, ok := relayPrincipalFromContext(r.Context())
	if !ok || principal.sandbox == nil || principal.assertion == "" {
		writeProblem(w, http.StatusNotFound, api.CodeNotFound, "Not found", "")
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeProblem(w, http.StatusMethodNotAllowed, api.CodeValidation, "Use POST", "")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, sandboxSelfRequestMax))
	if err != nil {
		writeProblem(w, http.StatusRequestEntityTooLarge, api.CodeValidation, "The request is too large", "")
		return
	}
	// One attempt: a checkpoint or an extension is not safe to repeat when
	// the first answer was lost.
	status, reply, err := s.apid.sandboxSelf(r.Context(), principal.assertion, body)
	if err != nil {
		writeProblem(w, http.StatusBadGateway, "outbound_sandbox_self_unavailable", "The platform did not answer; check the sandbox before you try again", "")
		return
	}
	contentType := "application/json"
	if status != http.StatusOK {
		contentType = "application/problem+json"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(reply) //nolint:gosec // JSON from apid, checked in sandboxSelf.
}

// sandboxSelf makes the call. A bare 404 is an assertion apid refuses or an
// apid without the route, which the session cannot tell apart or repair.
func (c *ApidAgentTools) sandboxSelf(ctx context.Context, assertion string, body []byte) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, api.RequestBudgetApidDefault)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+api.SandboxSelfActionsPath, bytes.NewReader(body))
	if err != nil {
		return 0, nil, fmt.Errorf("build sandbox self-service request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+assertion)
	resp, err := c.client.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("call apid: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	reply, err := io.ReadAll(io.LimitReader(resp.Body, sandboxSelfReplyMax))
	if err != nil {
		return 0, nil, fmt.Errorf("read apid's answer: %w", err)
	}
	if resp.StatusCode >= http.StatusInternalServerError || !json.Valid(reply) {
		return 0, nil, errors.New("apid gave no usable answer")
	}
	return resp.StatusCode, reply, nil
}
