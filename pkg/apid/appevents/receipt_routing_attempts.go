package appevents

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

const eventFanoutAttemptCursorPrefix = "efac1."

type eventFanoutAttemptScope struct {
	AppID          string `json:"app_id"`
	EventSource    string `json:"event_source"`
	EventID        string `json:"event_id"`
	SubscriptionID string `json:"subscription_id"`
	AcceptanceID   int64  `json:"acceptance_id,omitempty"`
}

type eventFanoutAttemptCursor struct {
	Version int `json:"v"`
	eventFanoutAttemptScope
	AttemptID int64 `json:"attempt_id"`
}

func (scope eventFanoutAttemptScope) encodeCursor(id int64) string {
	payload, _ := json.Marshal(eventFanoutAttemptCursor{Version: 1, eventFanoutAttemptScope: scope, AttemptID: id})
	return eventFanoutAttemptCursorPrefix + base64.RawURLEncoding.EncodeToString(payload)
}

func (scope eventFanoutAttemptScope) decodeCursor(raw string) (state.EventFanoutAttemptCursor, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return state.EventFanoutAttemptCursor{}, nil
	}
	const maxCursorBytes = 4096 // Identity fields can expand when escaped as JSON.
	encoded, ok := strings.CutPrefix(raw, eventFanoutAttemptCursorPrefix)
	if !ok || len(raw) > maxCursorBytes {
		return state.EventFanoutAttemptCursor{}, state.ErrInvalidArgument
	}
	payload, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return state.EventFanoutAttemptCursor{}, state.ErrInvalidArgument
	}
	var cursor eventFanoutAttemptCursor
	if json.Unmarshal(payload, &cursor) != nil || cursor.Version != 1 || cursor.eventFanoutAttemptScope != scope || cursor.AttemptID <= 0 {
		return state.EventFanoutAttemptCursor{}, state.ErrInvalidArgument
	}
	return state.EventFanoutAttemptCursor{ID: cursor.AttemptID}, nil
}

// ReadReceiptRoutingAttempts reads the routing history of a recipient already
// authorized by ReadEventReceipt. The acceptance ID pins both rows and cursors.
func (s *Service) ReadReceiptRoutingAttempts(ctx context.Context, receipt state.EventReceipt, recipient state.EventReceiptRecipient, before string, limit int) ([]api.EventFanoutAttemptResponse, string, error) {
	scope := eventFanoutAttemptScope{AppID: recipient.AppID, EventSource: receipt.EventSource, EventID: receipt.EventID,
		SubscriptionID: recipient.SubscriptionID, AcceptanceID: receipt.OutboxID}
	cursor, err := scope.decodeCursor(before)
	if err != nil {
		return nil, "", err
	}
	return s.readEventFanoutAttempts(ctx, scope, cursor, limit)
}

func (s *Service) readEventFanoutAttempts(ctx context.Context, scope eventFanoutAttemptScope, before state.EventFanoutAttemptCursor, limit int) ([]api.EventFanoutAttemptResponse, string, error) {
	store, ok := s.Host.Store().(state.EventFanoutAttemptHistoryStore)
	if !ok {
		return nil, "", errors.New("routing attempt history unavailable")
	}
	rows, err := store.ListEventFanoutAttemptsForApp(ctx, scope.AppID, limit+1, before, scope.EventSource, scope.EventID, scope.SubscriptionID)
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(rows) > limit {
		next = scope.encodeCursor(rows[limit-1].ID)
		rows = rows[:limit]
	}
	history := make([]api.EventFanoutAttemptResponse, 0, len(rows))
	for _, row := range rows {
		if scope.AcceptanceID != 0 && row.OutboxID != scope.AcceptanceID {
			return nil, "", state.ErrConflict
		}
		history = append(history, api.EventFanoutAttemptResponse{
			SubscriptionID: row.SubscriptionID, Action: row.Action, State: row.State, AttemptNumber: row.Attempts, FailureCode: row.FailureCode,
			FilterReason: row.FilterReason, FilterReasonCode: cmp.Or(row.FilterReasonCode, row.FilterReason),
			RetryStopReason: row.RetryStopReason, Retryable: row.Retryable, LastError: row.LastError, OccurredAt: row.OccurredAt,
			CapacityScope: row.CapacityScope, CapacityDeferrals: row.CapacityDeferrals, DetailsTruncated: row.DetailsTruncated,
		})
	}
	return history, next, nil
}
