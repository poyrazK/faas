package api

import "time"

type CacheSavedCheckRequest struct {
	RuleID     string              `json:"rule_id"`
	Inspection CacheInspectRequest `json:"inspection"`
}

type CacheSavedCheckVersionRequest struct {
	ExpectedContentVersion *string `json:"expected_content_version"`
}

type CacheSavedCheck struct {
	CacheSavedCheckRequest
	ExpectedContentVersion string              `json:"expected_content_version,omitempty"`
	ID                     string              `json:"id"`
	LastRun                *CacheSavedCheckRun `json:"last_run,omitempty"`
}

type CacheSavedCheckRun struct {
	ExpectedContentVersion string                         `json:"expected_content_version,omitempty"`
	CheckedAt              time.Time                      `json:"checked_at"`
	Result                 *CacheInspectResult            `json:"result,omitempty"`
	NeedsUpdate            bool                           `json:"needs_update,omitempty"`
	Gateways               []CacheSavedCheckGatewayResult `json:"gateways,omitempty"`
	Detail                 string                         `json:"detail,omitempty"`
}

// CacheSavedCheckGatewayResult is the metadata observed on one serving gateway.
type CacheSavedCheckGatewayResult struct {
	CheckedAt time.Time          `json:"checked_at"`
	Responded bool               `json:"responded"`
	Result    CacheInspectResult `json:"result"`
}
