package internalmail

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	q "github.com/onebox-faas/faas/pkg/internalmail/sqlc"
)

// A customer's message log and suppression list (ADR-20261209094951 §6).
// apid is the only caller; addresses travel in bodies, never in paths.

// TenantSuppressionRequest adds or releases one suppressed address. RequestID
// is a UUID that makes a retry return the first result.
type TenantSuppressionRequest struct {
	Address   string `json:"address"`
	RequestID string `json:"request_id"`
}

// tenantMessageCursor is "<created_at RFC3339Nano>~<message id>".
func tenantMessageCursor(m MessageResponse) string {
	return m.CreatedAt.UTC().Format(time.RFC3339Nano) + "~" + m.ID
}

func parseTenantMessageCursor(after string) (time.Time, string, error) {
	at, id, ok := strings.Cut(after, "~")
	created, err := time.Parse(time.RFC3339Nano, at)
	if !ok || err != nil || !canonicalOperatorID(id) {
		return time.Time{}, "", ErrInvalid
	}
	return created, id, nil
}

// tenantMessages lists messages newest first, each with its recipients;
// only senderApp's sends when it is set.
func (s *PGStore) tenantMessages(ctx context.Context, list OperatorList, senderApp string) (OperatorPage[MessageResponse], error) {
	params := q.TenantMessagesParams{Namespace: s.namespace, Status: list.Status, PageLimit: int32(list.Limit + 1), SenderApp: pgID(senderApp)}
	if list.After != "" {
		created, id, err := parseTenantMessageCursor(list.After)
		if err != nil {
			return OperatorPage[MessageResponse]{}, err
		}
		params.HasAfter, params.AfterCreated, params.AfterID = true, pgtype.Timestamptz{Time: created, Valid: true}, pgID(id)
	}
	rows, err := s.queries.TenantMessages(ctx, s.pool, params)
	if err != nil {
		return OperatorPage[MessageResponse]{}, err
	}
	items := make([]MessageResponse, 0, len(rows))
	ids := make([]pgtype.UUID, 0, len(rows))
	index := map[string]int{}
	for _, r := range rows {
		m := Message{ID: idString(r.ID), DomainID: idString(r.DomainID), CreatedAt: r.CreatedAt.Time, PayloadPrunedAt: timePointer(r.PayloadPrunedAt), SenderApp: idString(r.SenderApp),
			MessageTiming: MessageTiming{SendAt: timePointer(r.SendAt), ExpiresAt: timePointer(r.ExpiresAt)}}
		index[m.ID] = len(items)
		items = append(items, MessageResponse{Message: m, Recipients: []Recipient{}})
		ids = append(ids, r.ID)
	}
	recipients, err := s.queries.TenantMessageRecipients(ctx, s.pool, q.TenantMessageRecipientsParams{Namespace: s.namespace, MessageIds: ids})
	if err != nil {
		return OperatorPage[MessageResponse]{}, err
	}
	for _, r := range recipients {
		i := index[idString(r.MessageID)]
		items[i].Recipients = append(items[i].Recipients, recipientRow(r))
	}
	return operatorPage(items, list.Limit, tenantMessageCursor), nil
}

func (s *Service) getTenantMessages(w http.ResponseWriter, r *http.Request) {
	store, ok := s.Store.(*PGStore)
	if !ok || s.tenantNamespace == "" {
		respond(w, nil, ErrInvalid, 0)
		return
	}
	query := r.URL.Query()
	senders := query[TenantSenderAppQuery]
	if len(senders) > 1 || len(senders) == 1 && !canonicalSenderApp(senders[0]) {
		respond(w, nil, ErrInvalid, 0)
		return
	}
	senderApp := query.Get(TenantSenderAppQuery)
	query.Del(TenantSenderAppQuery)
	listReq := r.Clone(r.Context())
	listReq.URL.RawQuery = query.Encode()
	list, err := operatorList(listReq, false, true)
	if err != nil {
		respond(w, nil, err, 0)
		return
	}
	page, err := store.tenantMessages(r.Context(), list, senderApp)
	respond(w, page, err, http.StatusOK)
}

func (s *Service) getTenantSuppressions(w http.ResponseWriter, r *http.Request) {
	store, ok := s.Store.(*PGStore)
	if !ok || s.tenantNamespace == "" {
		respond(w, nil, ErrInvalid, 0)
		return
	}
	list, err := operatorList(r, false, false)
	if err != nil {
		respond(w, nil, err, 0)
		return
	}
	page, err := store.operatorSuppressions(r.Context(), list)
	respond(w, page, err, http.StatusOK)
}

func (s *Service) postTenantSuppression(w http.ResponseWriter, r *http.Request) {
	s.changeTenantSuppression(w, r, "add")
}

func (s *Service) postTenantSuppressionRelease(w http.ResponseWriter, r *http.Request) {
	s.changeTenantSuppression(w, r, "release")
}

// changeTenantSuppression applies a customer's add or release through the
// audited suppression control. A complaint suppression is never released
// (409 complaint_suppression_protected); releasing an address that is not
// suppressed is 404.
func (s *Service) changeTenantSuppression(w http.ResponseWriter, r *http.Request, action string) {
	var input TenantSuppressionRequest
	if !decode(w, r, &input) {
		return
	}
	store, ok := s.Store.(*PGStore)
	address, err := NormalizeSuppressionAddress(input.Address)
	if !ok || s.tenantNamespace == "" || err != nil || !canonicalOperatorID(input.RequestID) {
		respond(w, nil, ErrInvalid, 0)
		return
	}
	current, err := store.suppressionStatus(r.Context(), address)
	if err != nil {
		respond(w, nil, err, 0)
		return
	}
	if action == "release" && !current.Blocked {
		respond(w, nil, ErrNotFound, 0)
		return
	}
	if action == "add" && current.Blocked {
		respond(w, current, nil, http.StatusOK)
		return
	}
	revision := current.Revision
	req := SuppressionRequest{Address: address, ExpectedRevision: &revision, ConfirmedReviewed: action == "release",
		OperatorAuditInput: OperatorAuditInput{RequestID: input.RequestID, Actor: "customer", Reason: "customer_request", Evidence: "customer_api"}}
	record, err := store.changeSuppression(r.Context(), action, req, s.enabled)
	if errors.Is(err, ErrConflict) && action == "release" {
		err = ErrNotFound
	}
	if err != nil {
		respond(w, nil, err, 0)
		return
	}
	var status SuppressionStatus
	if err := json.Unmarshal(record.Result, &status); err != nil {
		respond(w, nil, err, 0)
		return
	}
	respond(w, status, nil, http.StatusOK)
}
