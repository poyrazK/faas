package objectstorage

import (
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// BackendThrottleError carries an explicit S3 multipart throttling response.
// It retains the usual availability error for callers outside recovery.
type BackendThrottleError struct {
	RetryAfter time.Duration
}

func (*BackendThrottleError) Error() string { return ErrUnavailable.Error() }
func (*BackendThrottleError) Unwrap() error { return ErrUnavailable }

func (p *S3) multipartThrottle(err error) *BackendThrottleError {
	// Owned nodes use SlowDown for admission pressure and can return
	// proof that a particular completion was rejected before freezing.
	if p.ownedNodeReceipts {
		return nil
	}
	var service smithy.APIError
	var response *smithyhttp.ResponseError
	if !errors.As(err, &service) || service.ErrorCode() != "SlowDown" ||
		!errors.As(err, &response) || response.Response == nil || response.Response.Response == nil {
		return nil
	}
	if status := response.HTTPStatusCode(); status != http.StatusServiceUnavailable && status != http.StatusTooManyRequests {
		return nil
	}
	throttle := &BackendThrottleError{}
	if headers := response.Response.Header.Values("Retry-After"); len(headers) == 1 {
		throttle.RetryAfter = parseMultipartRetryAfter(headers[0], time.Now())
	}
	return throttle
}

func parseMultipartRetryAfter(raw string, now time.Time) time.Duration {
	v := strings.TrimSpace(raw)
	if seconds, err := strconv.ParseUint(v, 10, 64); err == nil {
		return time.Duration(min(seconds, uint64(math.MaxInt64/int64(time.Second)))) * time.Second
	}
	if deadline, err := http.ParseTime(v); err == nil {
		return max(0, deadline.Sub(now))
	}
	return 0
}

func (p *S3) normalizeMultipartError(err error) error {
	if throttle := p.multipartThrottle(err); throttle != nil {
		return throttle
	}
	return normalize(err)
}
