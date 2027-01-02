package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// Imports of event history from another analytics tool (ADR-20270101182500).

// InsightImport is one import of event history into an environment.
// NextBatch is the batch it expects next: a client that stopped sends the
// same batches again from there.
type InsightImport struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Status      string     `json:"status"`
	From        time.Time  `json:"from"`
	Until       time.Time  `json:"until"`
	NextBatch   int64      `json:"next_batch"`
	Accepted    int64      `json:"accepted"`
	Dropped     int64      `json:"dropped"`
	CreatedAt   time.Time  `json:"created_at"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
}

// InsightImportAllowance is the account's import allowance for the calendar
// month in UTC. It is separate from the monthly event quota.
type InsightImportAllowance struct {
	Limit int64 `json:"limit"`
	Used  int64 `json:"used"`
}

// InsightImportNames are the event names and property keys the environment
// holds, and how many it may hold before an import can add no more. Live
// events may go further, so an import never takes their last names.
type InsightImportNames struct {
	Events        []string `json:"events"`
	EventsMax     int      `json:"events_max"`
	Properties    []string `json:"properties"`
	PropertiesMax int      `json:"properties_max"`
}

// InsightImportList is GET .../insights/imports, newest first. Earliest is
// the oldest event time an import can start from now.
type InsightImportList struct {
	Imports   []InsightImport        `json:"imports"`
	Allowance InsightImportAllowance `json:"allowance"`
	Earliest  time.Time              `json:"earliest"`
	Names     InsightImportNames     `json:"names"`
}

// StartInsightImportRequest is POST .../insights/imports. Fingerprint
// identifies the imported files and Settings how the client reads them, both
// SHA-256 in hex: the same pair continues the import that exists. Until
// defaults to now and From to the earliest time the plan keeps.
type StartInsightImportRequest struct {
	Fingerprint string     `json:"fingerprint"`
	Settings    string     `json:"settings"`
	Name        string     `json:"name"`
	From        *time.Time `json:"from,omitempty"`
	Until       *time.Time `json:"until,omitempty"`
}

// InsightImportEvent is one past event. CustomerID or CustomerRef names a
// customer; an event whose customer the account does not have is kept under
// its Subject alone, and dropped when it has none.
type InsightImportEvent struct {
	Name        string            `json:"name"`
	At          time.Time         `json:"at"`
	Subject     string            `json:"subject,omitempty"`
	CustomerID  string            `json:"customer_id,omitempty"`
	CustomerRef string            `json:"customer_ref,omitempty"`
	Value       int64             `json:"value,omitempty"`
	Properties  map[string]string `json:"properties,omitempty"`
}

// InsightImportIdentity says an anonymous identifier of the import is a user,
// as AnalyticsIdentify does for live events. It never re-points an identifier
// that already has a user.
type InsightImportIdentity struct {
	AnonymousID string `json:"anonymous_id"`
	Subject     string `json:"subject"`
}

// InsightImportBatchRequest is POST .../insights/imports/{id}/batches: batch
// number Batch, counted from 0. Sending a batch again adds nothing. Last
// completes the import.
type InsightImportBatchRequest struct {
	Batch      int64                   `json:"batch"`
	Events     []InsightImportEvent    `json:"events"`
	Identities []InsightImportIdentity `json:"identities,omitempty"`
	Last       bool                    `json:"last,omitempty"`
}

// InsightImportDropped counts a batch's events that were not stored.
type InsightImportDropped struct {
	Invalid         int `json:"invalid"`
	UnknownCustomer int `json:"unknown_customer"`
	NameLimit       int `json:"name_limit"`
}

// InsightImportBatchResult is a stored batch and the import after it.
type InsightImportBatchResult struct {
	Import   InsightImport        `json:"import"`
	Accepted int                  `json:"accepted"`
	Dropped  InsightImportDropped `json:"dropped"`
	Replayed bool                 `json:"replayed"`
}

// InsightImportDeletion is DELETE .../insights/imports/{id}: one step of an
// undo. Repeat the request until Done.
type InsightImportDeletion struct {
	Deleted int64 `json:"deleted"`
	Done    bool  `json:"done"`
}

// AnalyticsImportEarliest is the oldest event time an import on a plan with
// this retention can hold. It stays a day clear of the days that leave
// Postgres for the archive.
func AnalyticsImportEarliest(now time.Time, retentionDays int) time.Time {
	earliest := now.UTC().AddDate(0, 0, -retentionDays)
	if hot := AnalyticsHotStart(now).AddDate(0, 0, 1); hot.After(earliest) {
		return hot
	}
	return earliest
}

func insightImportsPath(project, environment string) string {
	return insightsPath(project, environment) + "/imports"
}

// ListProjectInsightImports lists an environment's history imports and the
// account's import allowance.
func (c *Client) ListProjectInsightImports(ctx context.Context, project, environment string) (InsightImportList, error) {
	var out InsightImportList
	err := c.do(ctx, http.MethodGet, insightImportsPath(project, environment), nil, &out)
	return out, err
}

// StartProjectInsightImport starts a history import, or returns the one that
// exists for the same files.
func (c *Client) StartProjectInsightImport(ctx context.Context, project, environment string, req StartInsightImportRequest) (InsightImport, error) {
	var out InsightImport
	err := c.do(ctx, http.MethodPost, insightImportsPath(project, environment), req, &out)
	return out, err
}

// AddProjectInsightImportBatch sends an import's next batch of events.
func (c *Client) AddProjectInsightImportBatch(ctx context.Context, project, environment, id string, req InsightImportBatchRequest) (InsightImportBatchResult, error) {
	var out InsightImportBatchResult
	err := c.do(ctx, http.MethodPost, insightImportsPath(project, environment)+"/"+url.PathEscape(id)+"/batches", req, &out)
	return out, err
}

// DeleteProjectInsightImport deletes part of an import's events; repeat it
// until Done.
func (c *Client) DeleteProjectInsightImport(ctx context.Context, project, environment, id string) (InsightImportDeletion, error) {
	var out InsightImportDeletion
	err := c.do(ctx, http.MethodDelete, insightImportsPath(project, environment)+"/"+url.PathEscape(id), nil, &out)
	return out, err
}
