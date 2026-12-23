package analyticsrollup

import (
	"errors"
	"fmt"
	"strconv"
)

// ErrStatusFilterUncovered is returned when a status filter is asked of a
// window the rollups do not cover: the raw rows are capped per plan, so a
// filtered count from them would be short without saying so.
var ErrStatusFilterUncovered = errors.New("analytics rollups do not cover the window of a status filter")

// StatusFilter keeps the requests whose HTTP status is in [Min, Max]. The
// zero value keeps every request.
type StatusFilter struct {
	Min, Max int32
	// Label is the filter as the caller wrote it: a code (404) or a class (4xx).
	Label string
}

// Active reports whether the filter keeps only some statuses.
func (f StatusFilter) Active() bool { return f.Max != 0 }

// ParseStatusFilter reads a status filter: one HTTP status code (100-599)
// or a class, 1xx to 5xx. Empty is no filter.
func ParseStatusFilter(raw string) (StatusFilter, error) {
	if raw == "" {
		return StatusFilter{}, nil
	}
	invalid := fmt.Errorf("status must be an HTTP status code (100-599) or a class (1xx, 2xx, 3xx, 4xx, 5xx)")
	if len(raw) != 3 {
		return StatusFilter{}, invalid
	}
	if (raw[1] == 'x' || raw[1] == 'X') && (raw[2] == 'x' || raw[2] == 'X') {
		if raw[0] < '1' || raw[0] > '5' {
			return StatusFilter{}, invalid
		}
		class := int32(raw[0]-'0') * 100
		return StatusFilter{Min: class, Max: class + 99, Label: string(raw[0]) + "xx"}, nil
	}
	code, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || code < 100 || code > 599 {
		return StatusFilter{}, invalid
	}
	return StatusFilter{Min: int32(code), Max: int32(code), Label: raw}, nil
}
