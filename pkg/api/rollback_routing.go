package api

import "time"

// RollbackRouting reports the gateways that have installed a traffic shift.
type RollbackRouting struct {
	Generation           int64      `json:"generation"`
	Status               string     `json:"status"`
	ExpectedGateways     int        `json:"expected_gateways"`
	AcknowledgedGateways int        `json:"acknowledged_gateways"`
	AppliedAt            *time.Time `json:"applied_at,omitempty"`
}

func (r *RollbackRouting) Confirmed() bool {
	return r != nil && r.Generation > 0 && r.Status == "applied" && r.AppliedAt != nil &&
		r.ExpectedGateways > 0 && r.ExpectedGateways == r.AcknowledgedGateways
}
