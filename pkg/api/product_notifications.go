package api

import "time"

// Trial notification kinds (ADR-20261022180921 amendment 1), shown only to
// members who can manage billing.
const (
	ProductTrialEndsSoon     = "trial_ends_soon"
	ProductTrialEndsTomorrow = "trial_ends_tomorrow"
	ProductTrialConverted    = "trial_converted"
	ProductTrialFellBack     = "trial_fell_back"
)

// API key notification kinds (ADR-20261216185411), shown only to members who
// can manage keys, 7 days and 1 day before a key that has no replacement
// expires.
const (
	ProductKeyExpiresSoon     = "key_expires_soon"
	ProductKeyExpiresTomorrow = "key_expires_tomorrow"
)

// Notifications project current retained sources; read state is workspace-shared.
type ProductNotification struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`
	ReferenceID string    `json:"reference_id"`
	Feature     string    `json:"feature,omitempty"`
	HelpKind    string    `json:"help_kind,omitempty"`
	OccurredAt  time.Time `json:"occurred_at"`
	Revision    string    `json:"revision"`
	Read        bool      `json:"read"`
	ReadVersion int64     `json:"read_version"`
}

type ProductNotificationPage struct {
	AccountID      string                `json:"account_id"`
	AppID          string                `json:"app_id"`
	TenantID       string                `json:"tenant_id"`
	Items          []ProductNotification `json:"items"`
	UnreadCount    int64                 `json:"unread_count"`
	NextCursor     string                `json:"next_cursor,omitempty"`
	WindowStart    time.Time             `json:"window_start"`
	ObservedAt     time.Time             `json:"observed_at"`
	ReadStateScope string                `json:"read_state_scope"`
}

type ProductNotificationUpdate struct {
	ID              string `json:"id"`
	Revision        string `json:"revision"`
	ExpectedVersion *int64 `json:"expected_version"`
	Read            *bool  `json:"read"`
}
