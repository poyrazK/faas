package apidserver_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apid/object"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261215090000: only apid's own failures are "unavailable", the result
// FaasJobPrefixRunsFailing counts. A task that gave up is "canceled" (a
// cancel from apid's side is not), and a row that is gone (a closed account,
// a deleted bucket) is a refusal.
func TestJobPrefixTaskRequestResults(t *testing.T) {
	live := httptest.NewRequest(http.MethodGet, "/v1/runtime/job-runs/r/tasks/0/object-credentials", nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	gone := live.WithContext(ctx)
	storeDown := errors.New("pq: connection refused")
	for _, tc := range []struct {
		r        *http.Request
		err      error
		notFound string
		want     string
	}{
		{live, storeDown, "refused", "unavailable"},
		{gone, storeDown, "refused", "canceled"},
		{live, fmt.Errorf("query: %w", context.Canceled), "refused", "unavailable"},
		{live, fmt.Errorf("account: %w", state.ErrNotFound), "refused", "refused"},
		{live, state.ErrNotFound, "bucket_unavailable", "bucket_unavailable"},
	} {
		if got := apidserver.JobPrefixFailureResult(tc.r, tc.err, tc.notFound); got != tc.want {
			t.Errorf("JobPrefixFailureResult(canceled %v, %v, %q) = %q, want %q", tc.r.Context().Err() != nil, tc.err, tc.notFound, got, tc.want)
		}
	}
	// A credential issue's result follows the status its problem answered
	// with: the customer's budget or limit, the customer's bucket, or apid.
	for _, tc := range []struct {
		r    *http.Request
		err  error
		want string
	}{
		{live, object.ErrWorkloadCredentialLimit, "limit"},
		{live, state.ErrObjectBudget, "limit"},
		{live, state.ErrConflict, "bucket_unavailable"},
		{live, state.ErrNotFound, "bucket_unavailable"},
		{live, fmt.Errorf("provider: %w", objectstorage.ErrNotFound), "unavailable"},
		{gone, storeDown, "canceled"},
		{live, storeDown, "unavailable"},
	} {
		if got := apidserver.JobPrefixIssueResultFor(tc.r, tc.err); got != tc.want {
			t.Errorf("JobPrefixIssueResultFor(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

// Listing errors a retry may fix are retried with backoff whoever caused
// them; a reached budget counts as the customer's (refused), missing storage
// behind a ready bucket and provider outages as the platform's.
func TestJobPrefixListingErrorsCustomerVsPlatform(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("record: %w", state.ErrObjectBudget), "refused"},
		{fmt.Errorf("list: %w", objectstorage.ErrNotFound), "retrying"},
		{fmt.Errorf("list: %w", objectstorage.ErrUnavailable), "retrying"},
		{errors.New("connection reset"), "retrying"},
	} {
		retried, got := apidserver.JobPrefixListingRetry(tc.err)
		if !retried || got != tc.want {
			t.Errorf("JobPrefixListingRetry(%v) = %v %q, want retried %q", tc.err, retried, got, tc.want)
		}
	}
}
