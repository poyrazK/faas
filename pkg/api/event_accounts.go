package api

import "time"

// InsightEventAccountsMaxRange bounds the period whose accounts are listed.
const InsightEventAccountsMaxRange = 7 * 24 * time.Hour

// InsightEventAccountsRequest identifies one rendered trend bucket.
type InsightEventAccountsRequest struct {
	Event             string            `json:"event"`
	From              time.Time         `json:"from"`
	Until             time.Time         `json:"until"`
	Where             map[string]string `json:"where,omitempty"`
	After             string            `json:"after,omitempty"`
	Cohort            string            `json:"cohort,omitempty"`
	CohortRefreshedAt *time.Time        `json:"cohort_refreshed_at,omitempty"`
}

type InsightEventAccount struct {
	CustomerID  string    `json:"customer_id"`
	Name        string    `json:"name,omitempty"`
	ExternalRef string    `json:"external_ref,omitempty"`
	Events      int64     `json:"events"`
	FirstAt     time.Time `json:"first_at"`
	LastAt      time.Time `json:"last_at"`
}

type InsightEventAccountsPage struct {
	From       time.Time             `json:"from"`
	Until      time.Time             `json:"until"`
	Total      int64                 `json:"total"`
	Events     int64                 `json:"events"`
	Accounts   []InsightEventAccount `json:"accounts"`
	NextCursor string                `json:"next_cursor,omitempty"`
}
