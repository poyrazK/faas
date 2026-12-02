package api

import (
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/lazyregexp"
)

// DataAPIEmbeddingStatusPath is where a Data API runtime reports embedding
// progress under its usage workload identity (ADR-20261129170000).
const DataAPIEmbeddingStatusPath = "/v1/runtime/data-api/embedding-status"

var (
	dataAPIEmbeddingTable = lazyregexp.New(`^[a-z_][a-z0-9_]{0,62}$`)
	dataAPIEmbeddingModel = lazyregexp.New(`^[A-Za-z0-9][A-Za-z0-9._:/@-]{0,127}$`)
)

// DataAPIEmbeddingReport is a runtime's private embedding progress report,
// read from its embedding queue: per embedded table, rows waiting to be
// embedded and rows that failed.
type DataAPIEmbeddingReport struct {
	Version        int                           `json:"version"`
	Tables         []DataAPIEmbeddingTableReport `json:"tables"`
	LastEmbeddedAt *time.Time                    `json:"last_embedded_at,omitempty"`
}

// DataAPIEmbeddingTableReport is one embedded table's progress.
type DataAPIEmbeddingTableReport struct {
	Table           string     `json:"table"`
	Model           string     `json:"model"`
	Pending         int64      `json:"pending"`
	Failed          int64      `json:"failed"`
	OldestPendingAt *time.Time `json:"oldest_pending_at,omitempty"`
	LastFailureCode string     `json:"last_failure_code,omitempty"`
}

// DataAPIEmbeddingStatus is the embedding progress a runtime last reported.
type DataAPIEmbeddingStatus struct {
	ReportedAt     time.Time                     `json:"reported_at"`
	Tables         []DataAPIEmbeddingTableReport `json:"tables"`
	LastEmbeddedAt *time.Time                    `json:"last_embedded_at,omitempty"`
}

// Validate checks a report's version, bounds and times against now.
func (r DataAPIEmbeddingReport) Validate(now time.Time) error {
	if r.Version != 1 {
		return errors.New("version must be 1")
	}
	if r.Tables == nil || len(r.Tables) > DataAPIEmbeddingReportTablesMax {
		return errors.New("tables must list at most 64 embedded tables")
	}
	seen := map[string]bool{}
	for _, t := range r.Tables {
		if !dataAPIEmbeddingTable.MatchString(t.Table) || seen[t.Table] || !dataAPIEmbeddingModel.MatchString(t.Model) {
			return errors.New("each table needs a distinct lower-case name and a model name")
		}
		seen[t.Table] = true
		if t.Pending < 0 || t.Pending > DataAPIChangeHookReportCountMax || t.Failed < 0 || t.Failed > DataAPIChangeHookReportCountMax {
			return errors.New("pending and failed must be counts within bounds")
		}
		if (t.Pending == 0) != (t.OldestPendingAt == nil) {
			return errors.New("oldest_pending_at is set exactly when rows are pending")
		}
		if t.LastFailureCode != "" && !dataAPIChangeFailureCode.MatchString(t.LastFailureCode) {
			return errors.New("last_failure_code must be a lowercase code of at most 64 bytes")
		}
		if !reportTimeValid(t.OldestPendingAt, now) {
			return errors.New("report times must not be in the future")
		}
	}
	if !reportTimeValid(r.LastEmbeddedAt, now) {
		return errors.New("report times must not be in the future")
	}
	return nil
}

func reportTimeValid(at *time.Time, now time.Time) bool {
	return at == nil || (!at.After(now.Add(DataAPIChangeHookReportClockSkew)) && at.Year() >= 2000)
}
