package main

import (
	"context"
	"errors"
	"math"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestBucketDownloadSigningQuotaBackoff(t *testing.T) {
	full := &api.APIError{Problem: api.Problem{Status: http.StatusConflict, LimitKind: "active_url_capabilities"}}

	t.Run("honors hint", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			hinted := *full
			seconds := int64(1)
			hinted.Problem.RetryAfterSeconds = &seconds
			start := time.Now()
			var attempts int
			result, err := retryBucketTransferSigning(t.Context(), nil, func() (string, error) {
				attempts++
				if attempts == 1 {
					return "", &hinted
				}
				return "signed", nil
			})
			elapsed := time.Since(start)
			if err != nil || result != "signed" || attempts != 2 || elapsed < time.Second || elapsed > 1250*time.Millisecond {
				t.Fatalf("hinted retry took %s and %d attempts, result %q, error %v", elapsed, attempts, result, err)
			}
		})
	})

	t.Run("older server and bounded budget", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			var attempts []time.Time
			_, err := retryBucketTransferSigning(t.Context(), nil, func() (string, error) {
				attempts = append(attempts, time.Now())
				return "", full
			})
			elapsed := time.Since(start)
			if !errors.Is(err, full) || elapsed > bucketDownloadSigningRetryBudget ||
				elapsed < bucketDownloadSigningRetryBudget-2500*time.Millisecond {
				t.Fatalf("quota budget ended at %s with %v", elapsed, err)
			}
			for i := 1; i < len(attempts); i++ {
				delay := attempts[i].Sub(attempts[i-1])
				if delay < 100*time.Millisecond || delay > 2500*time.Millisecond {
					t.Errorf("attempt %d retried after %s", i+1, delay)
				}
			}
		})
	})

	t.Run("cancellation interrupts the wait", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
			defer cancel()
			var attempts int
			_, err := retryBucketTransferSigning(ctx, nil, func() (string, error) {
				attempts++
				return "", full
			})
			if !errors.Is(err, context.DeadlineExceeded) || attempts != 1 {
				t.Fatalf("canceled download made %d attempts with %v", attempts, err)
			}
		})
	})
}

func TestBucketDownloadSigningQuotaDoesNotRetryOtherFailures(t *testing.T) {
	hint := int64(math.MaxInt64)
	for _, tc := range []struct {
		name    string
		problem api.Problem
	}{
		{name: "monthly authorizations", problem: api.Problem{Status: http.StatusPaymentRequired, LimitKind: "authorizations"}},
		{name: "unrelated conflict", problem: api.Problem{Status: http.StatusConflict, Code: "object_storage_conflict"}},
		{name: "hint beyond budget", problem: api.Problem{Status: http.StatusConflict, LimitKind: "active_url_capabilities", RetryAfterSeconds: &hint}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				want := &api.APIError{Problem: tc.problem}
				var attempts int
				_, err := retryBucketTransferSigning(t.Context(), nil, func() (string, error) {
					attempts++
					return "", want
				})
				if !errors.Is(err, want) || attempts != 1 || time.Since(start) != 0 {
					t.Fatalf("quota failure made %d attempts after %s with %v", attempts, time.Since(start), err)
				}
			})
		})
	}
}
