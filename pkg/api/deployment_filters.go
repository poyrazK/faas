package api

import (
	"errors"
	"net/url"
	"time"

	"github.com/onebox-faas/faas/pkg/lazyregexp"
)

// DeploymentHistoryFilter selects a single app's deployments before paging.
// Zero times are open bounds on created_at. Both supplied bounds are inclusive.
type DeploymentHistoryFilter struct {
	CommitSHA, Status, Environment string
	Since, Until                   time.Time
}

var ErrDeploymentFiltersUnsupported = errors.New("the deployment API did not confirm status, environment or time filtering")

// time.Parse alone accepts offsets like +24:00 and silently drops digits
// after nanoseconds. Either can change which deployments are included.
var deploymentTimePattern = lazyregexp.New(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)

func deploymentTime(raw string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil || !deploymentTimePattern.MatchString(raw) || t.IsZero() || t.UTC().Year() < 1 || t.UTC().Year() > 9999 {
		return time.Time{}, errors.New("use RFC3339 timestamps with a timezone and at most nine fractional digits for since and until")
	}
	return t.UTC(), nil
}

func NewDeploymentHistoryFilter(commit, status, environment, since, until string) (DeploymentHistoryFilter, error) {
	f := DeploymentHistoryFilter{CommitSHA: commit, Status: status, Environment: environment}
	var err error
	if f.Since, err = deploymentTime(since); err != nil {
		return DeploymentHistoryFilter{}, err
	}
	if f.Until, err = deploymentTime(until); err != nil {
		return DeploymentHistoryFilter{}, err
	}
	return f, f.Validate()
}

func (f DeploymentHistoryFilter) Validate() error {
	if f.CommitSHA != "" && !ValidSourceConfigurationCommit(f.CommitSHA) {
		return errors.New("provide one full lowercase 40-character Git commit_sha")
	}
	switch f.Status {
	case "", "pending", "building", "imaging", "snapshotting", "live", "failed", "superseded", "cancelled", "built":
	default:
		return errors.New("status must be pending, building, imaging, snapshotting, live, failed, superseded, cancelled or built")
	}
	if f.Environment != "" && ValidateScope(f.Environment) != nil {
		return errors.New("use default or an exact deployment environment slug")
	}
	if !f.Until.IsZero() && f.Since.After(f.Until) {
		return errors.New("since must be at or before until")
	}
	return nil
}

func (f DeploymentHistoryFilter) HasRange() bool {
	return !f.Since.IsZero() || !f.Until.IsZero()
}

// Extended filters require positive confirmation from the server. Legacy
// commit-only clients can still walk unfiltered pages and check each SHA.
func (f DeploymentHistoryFilter) RequiresConfirmation() bool {
	return f.Status != "" || f.Environment != "" || f.HasRange()
}

func (f DeploymentHistoryFilter) query() url.Values {
	q := url.Values{}
	if f.CommitSHA != "" {
		q.Set("commit_sha", f.CommitSHA)
	}
	if f.Status != "" {
		q.Set("status", f.Status)
	}
	if f.Environment != "" {
		q.Set("environment", f.Environment)
	}
	if !f.Since.IsZero() {
		q.Set("since", f.Since.UTC().Format(time.RFC3339Nano))
	}
	if !f.Until.IsZero() {
		q.Set("until", f.Until.UTC().Format(time.RFC3339Nano))
	}
	return q
}

// Binding preserves existing unfiltered and commit-only continuations.
func (f DeploymentHistoryFilter) Binding() string {
	if !f.RequiresConfirmation() {
		return f.CommitSHA
	}
	return f.query().Encode()
}

func (f DeploymentHistoryFilter) Matches(commit, status, scope string, created time.Time) bool {
	if scope == "" {
		scope = DefaultEnvScope
	}
	return (f.CommitSHA == "" || f.CommitSHA == commit) &&
		(f.Status == "" || f.Status == status) &&
		(f.Environment == "" || f.Environment == scope) &&
		(f.Since.IsZero() || !created.Before(f.Since)) &&
		(f.Until.IsZero() || !created.After(f.Until))
}
