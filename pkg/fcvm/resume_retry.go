package fcvm

import (
	"context"
	"errors"
	"io"
	"syscall"
	"time"
)

// Snapshot transport reset can close a newly accepted vsock connection before
// the guest consumes its resume request. Retry only transport closure; a NACK
// remains terminal. Every attempt performs the full entropy/clock hook and must
// receive ACK=0 before Restore may expose the VM as ready.
func retryResumeTransport(ctx context.Context, attempt func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, resumeHookBudget(ctx))
	defer cancel()
	for n := 0; ; n++ {
		err := attempt(ctx)
		if err == nil || n == 2 || ctx.Err() != nil || !isResumeTransportReset(err) {
			return err
		}
		timer := time.NewTimer(10 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// sessionResumeHookBudget is resumeHookDialDeadline for a sandbox session's
// own capture. An app's snapshot is a cache, and a cold boot beats
// waiting long for it. A session's capture is the only copy of its
// processes and memory, which a cold boot loses, so a guest that is slow to
// read its memory back gets longer.
const sessionResumeHookBudget = 20 * time.Second

type resumeHookBudgetKey struct{}

func withSessionResumeHookBudget(ctx context.Context) context.Context {
	return context.WithValue(ctx, resumeHookBudgetKey{}, sessionResumeHookBudget)
}

// resumeHookBudget bounds the whole resume hook of the restore ctx is for.
func resumeHookBudget(ctx context.Context) time.Duration {
	if d, ok := ctx.Value(resumeHookBudgetKey{}).(time.Duration); ok {
		return d
	}
	return resumeHookDialDeadline
}

func isResumeTransportReset(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
}
