package api

import "time"

const (
	AnalyticsPathWindow      = 30 * time.Minute
	AnalyticsPathSteps       = 3
	AnalyticsPathBranches    = 5
	AnalyticsPathMaxAccounts = 50_000
)

type InsightEventPathsRequest struct {
	Event string    `json:"event"`
	From  time.Time `json:"from"`
	Until time.Time `json:"until"`
}

type InsightEventPathBranch struct {
	Event           string                   `json:"event"`
	Accounts        int64                    `json:"accounts"`
	StoppedAccounts int64                    `json:"stopped_accounts"`
	OtherAccounts   int64                    `json:"other_accounts"`
	Children        []InsightEventPathBranch `json:"children"`
}

type InsightEventPaths struct {
	Query       InsightEventPathsRequest `json:"query"`
	Root        InsightEventPathBranch   `json:"root"`
	OpenWindows int64                    `json:"open_windows"`
}

type InsightEventPathAccountsRequest struct {
	Query    InsightEventPathsRequest `json:"query"`
	Prefix   []string                 `json:"prefix"`
	Terminal bool                     `json:"terminal,omitempty"`
	After    string                   `json:"after,omitempty"`
}

type InsightEventPathAccount struct {
	CustomerID  string    `json:"customer_id"`
	Name        string    `json:"name,omitempty"`
	ExternalRef string    `json:"external_ref,omitempty"`
	StartedAt   time.Time `json:"started_at"`
	Events      []string  `json:"events"`
}

type InsightEventPathAccountsPage struct {
	From       time.Time                 `json:"from"`
	Until      time.Time                 `json:"until"`
	Total      int64                     `json:"total"`
	Accounts   []InsightEventPathAccount `json:"accounts"`
	NextCursor string                    `json:"next_cursor,omitempty"`
}
