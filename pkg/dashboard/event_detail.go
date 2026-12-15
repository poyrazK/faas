package dashboard

import (
	"cmp"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// EventDetailData contains the retained receipt and the visible recipient page.
type EventDetailData struct {
	Source, ID, ErrorMessage, NextPageURL string
	ReplayMessage, ActionCSRF             string
	Receipt                               *api.EventReceiptResponse
	Recipients                            []EventDetailRecipient
}

type EventDetailRecipient struct {
	api.EventReceiptRecipientResponse
	AttemptsURL, OlderAttemptsURL, AttemptsMessage string
	AttemptsSelected                               bool
	Attempts                                       []api.InvocationAttemptResponse
	ReplayURL, DeadLetterID                        string
	ReplayGeneration                               int64
	RoutingAttemptsURL, OlderRoutingAttemptsURL    string
	RoutingAttemptsMessage, RoutingRetryURL        string
	RoutingAttemptsSelected                        bool
	RoutingRetryExpired                            bool
	RoutingAttempts                                []EventDetailRoutingAttempt
}

type EventDetailRoutingAttempt api.EventFanoutAttemptResponse

func (a EventDetailRoutingAttempt) RoutingReason() string {
	return eventFilterReasonLabel(a.FilterReasonCode, a.FilterReason)
}

func (r EventDetailRecipient) RoutingReason() string {
	if r.Routing.State != "filtered" {
		return ""
	}
	if label := eventFilterReasonLabel(r.Routing.FilterReasonCode, r.Routing.FilterReason); label != "" {
		return label
	}
	return "Detailed filter reason unavailable."
}

func eventFilterReasonLabel(code, legacy string) string {
	reason := cmp.Or(code, legacy)
	switch reason {
	case api.EventRoutingFilterReasonSchemaVersionMismatch:
		return "The subscription did not accept this schema version."
	case api.EventRoutingFilterReasonContentMismatch:
		return "The event did not match the subscription's content filter."
	case api.EventRoutingFilterReasonSubscriptionDisabledOrRemoved:
		return "The subscription was disabled or removed after this event was accepted."
	default:
		return strings.ReplaceAll(reason, "_", " ")
	}
}
