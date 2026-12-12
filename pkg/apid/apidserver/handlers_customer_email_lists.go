package apidserver

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Customer email message log, batch send and suppressions
// (ADR-20261209094951 §6).

// emailPageLimit reads ?limit (1–100, default 50).
func emailPageLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	v := r.URL.Query().Get("limit")
	if v == "" {
		return 50, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 100 {
		api.WriteProblem(w, api.ErrValidation("limit must be between 1 and 100"))
		return 0, false
	}
	return n, true
}

// listEmailMessages pages the message log newest first; ?status keeps
// messages with a recipient in that status.
func (s *server) listEmailMessages(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ns, ok := s.emailNamespace(w, acct)
	if !ok {
		return
	}
	limit, ok := emailPageLimit(w, r)
	if !ok {
		return
	}
	page, err := s.customerEmailClient.Messages(r.Context(), ns, r.URL.Query().Get("after"), r.URL.Query().Get("status"), senderAppID(r.Context()), limit)
	if err != nil {
		writeCustomerEmailProblem(w, err)
		return
	}
	out := api.ListEmailMessagesResponse{Messages: []api.EmailMessage{}, Next: page.Next}
	for _, m := range page.Items {
		out.Messages = append(out.Messages, emailMessage(m))
	}
	writeJSON(w, http.StatusOK, out)
}

// sendEmailBatch admits each message in order and reports each outcome. A
// refused message does not stop the rest; every message carries its own
// idempotency key, so retrying the whole batch is safe.
func (s *server) sendEmailBatch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ns, ok := s.emailNamespace(w, acct)
	if !ok {
		return
	}
	var req api.SendEmailBatchRequest
	if err := decodeJSONSized(r, &req, api.CustomerMailBatchMaxBytes); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	if err := validateEmailBatch(req); err != nil {
		api.WriteProblem(w, err)
		return
	}
	if problem := s.emailHoldProblem(r.Context(), acct, ns); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	out := api.SendEmailBatchResponse{Results: make([]api.SendEmailBatchResult, 0, len(req.Messages))}
	for _, item := range req.Messages {
		m, err := s.admitEmail(r.Context(), acct, ns, item.IdempotencyKey, item.SendEmailRequest)
		if err != nil {
			out.Results = append(out.Results, api.SendEmailBatchResult{Error: customerEmailProblem(err)})
			continue
		}
		out.Results = append(out.Results, api.SendEmailBatchResult{Message: &m})
	}
	writeJSON(w, http.StatusOK, out)
}

func validateEmailBatch(req api.SendEmailBatchRequest) *api.Problem {
	if n := len(req.Messages); n == 0 || n > api.CustomerMailBatchMaxMessages {
		return api.NewProblem(http.StatusBadRequest, "email_batch_size", "Batch size out of range",
			fmt.Sprintf("A batch holds 1 to %d messages; got %d", api.CustomerMailBatchMaxMessages, n))
	}
	seen := make(map[string]bool, len(req.Messages))
	for i, item := range req.Messages {
		if item.IdempotencyKey == "" || len(item.IdempotencyKey) > 255 || seen[item.IdempotencyKey] {
			return api.ErrValidation(fmt.Sprintf("messages[%d].idempotency_key must be set, at most 255 bytes and unique in the batch", i))
		}
		seen[item.IdempotencyKey] = true
	}
	return nil
}

func (s *server) listEmailSuppressions(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ns, ok := s.emailNamespace(w, acct)
	if !ok {
		return
	}
	limit, ok := emailPageLimit(w, r)
	if !ok {
		return
	}
	page, err := s.customerEmailClient.Suppressions(r.Context(), ns, r.URL.Query().Get("after"), limit)
	if err != nil {
		writeCustomerEmailProblem(w, err)
		return
	}
	out := api.ListEmailSuppressionsResponse{Suppressions: []api.EmailSuppression{}, Next: page.Next}
	for _, sp := range page.Items {
		out.Suppressions = append(out.Suppressions, api.EmailSuppression{Address: sp.Address, Reason: sp.Reason, CreatedAt: sp.CreatedAt})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) addEmailSuppression(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.changeEmailSuppression(w, r, acct, false)
}

func (s *server) releaseEmailSuppression(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.changeEmailSuppression(w, r, acct, true)
}

// changeEmailSuppression adds or releases one address. The address rides in
// the body so it stays out of URLs and access logs. An Idempotency-Key that
// is a UUID makes a retry return the first result.
func (s *server) changeEmailSuppression(w http.ResponseWriter, r *http.Request, acct state.Account, release bool) {
	ns, ok := s.emailNamespace(w, acct)
	if !ok {
		return
	}
	var req api.EmailSuppressionRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	requestID := r.Header.Get("Idempotency-Key")
	if _, err := uuid.Parse(requestID); err != nil {
		requestID = uuid.NewString()
	}
	change := s.customerEmailClient.AddSuppression
	if release {
		change = s.customerEmailClient.ReleaseSuppression
	}
	st, err := change(r.Context(), ns, req.Address, requestID)
	if err != nil {
		writeCustomerEmailProblem(w, err)
		return
	}
	writeJSON(w, http.StatusOK, api.EmailSuppressionStatus{Address: st.Address, Suppressed: st.Blocked, Reason: st.Reason})
}
