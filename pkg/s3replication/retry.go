package s3replication

import (
	"math/rand/v2"
	"time"
)

const (
	maxConfirmedWriteFailures = 8
	maxRetryStreak            = 6 // Both delay ceilings are reached by this streak.
	awaitingReceipt           = "awaiting_receipt"
)

func retry(code string) Outcome {
	return Outcome{State: "pending", Code: code}
}

// Only a terminal attempt that can safely be replaced spends the budget.
func retryFailedWrite(work Work, code string) Outcome {
	outcome := retry(code)
	if work.ConfirmedFailures >= maxConfirmedWriteFailures-1 {
		outcome = blocked(code)
	}
	outcome.ClearAttempt = true
	outcome.ConfirmedFailure = true
	return outcome
}

func retryDisposition(code string) string {
	switch code {
	case "awaiting_write_receipt", "awaiting_delete_receipt", "awaiting_multipart_completion",
		"multipart_session_pending", "multipart_expiration_pending", "multipart_abort_pending":
		return awaitingReceipt
	default:
		return "backing_off"
	}
}

func scheduleRetry(work Work, outcome *Outcome) {
	if outcome.State != "pending" {
		return
	}
	outcome.RetryStreak = 1
	if work.RetryCode == outcome.Code {
		outcome.RetryStreak = min(maxRetryStreak, work.RetryStreak+1)
	}
	base, ceiling := 15*time.Second, 5*time.Minute
	if retryDisposition(outcome.Code) == awaitingReceipt {
		base, ceiling = 5*time.Second, 30*time.Second
	}
	window := min(base<<(outcome.RetryStreak-1), ceiling)
	// Equal jitter keeps even the shortest retry away from a tight loop.
	outcome.RetryAfter = window/2 + rand.N(window-window/2)
}
