package analyticsrollup

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/requestanalytics"
)

// ErrValueFilterUncovered is returned when a country or consumer filter is
// asked of a window the rollups do not cover, for the reason
// ErrStatusFilterUncovered gives.
var ErrValueFilterUncovered = errors.New("analytics rollups do not cover the window of a country or consumer filter")

// unknownCountry is the stored country of a request without one.
const unknownCountry = "__unknown__"

// ValueFilter keeps the requests of one country or one API consumer. The
// zero value keeps every request. Each rollup row describes one dimension,
// so the filter reads the rows of its own kind and cannot be crossed with a
// route, a status or another grouping.
type ValueFilter struct {
	// Kind is the analytics dimension: country or consumer_id.
	Kind string
	// Value is the dimension's stored value.
	Value string
}

// Active reports whether the filter keeps only one value.
func (f ValueFilter) Active() bool { return f.Kind != "" }

// Country is the filter's country, empty for another kind.
func (f ValueFilter) Country() string { return f.valueOf(requestanalytics.KindCountry) }

// ConsumerID is the filter's API consumer, empty for another kind.
func (f ValueFilter) ConsumerID() string { return f.valueOf(requestanalytics.KindConsumerID) }

func (f ValueFilter) valueOf(kind string) string {
	if f.Kind != kind {
		return ""
	}
	return f.Value
}

// ParseValueFilter reads the country and consumer_id filters. At most one
// may be set: a two-letter country code or __unknown__, or an API consumer's
// UUID or __anonymous__.
func ParseValueFilter(country, consumerID string) (ValueFilter, error) {
	switch {
	case country != "" && consumerID != "":
		return ValueFilter{}, fmt.Errorf("country and consumer_id cannot be combined")
	case country != "":
		if country == unknownCountry {
			return ValueFilter{Kind: requestanalytics.KindCountry, Value: country}, nil
		}
		code := strings.ToUpper(country)
		if len(code) != 2 || code[0] < 'A' || code[0] > 'Z' || code[1] < 'A' || code[1] > 'Z' {
			return ValueFilter{}, fmt.Errorf("country must be a two-letter country code (US, DE) or %s", unknownCountry)
		}
		return ValueFilter{Kind: requestanalytics.KindCountry, Value: code}, nil
	case consumerID != "":
		if consumerID == requestanalytics.AnonymousConsumer {
			return ValueFilter{Kind: requestanalytics.KindConsumerID, Value: consumerID}, nil
		}
		id, err := uuid.Parse(consumerID)
		if err != nil {
			return ValueFilter{}, fmt.Errorf("consumer_id must be an API consumer's UUID or %s", requestanalytics.AnonymousConsumer)
		}
		return ValueFilter{Kind: requestanalytics.KindConsumerID, Value: id.String()}, nil
	default:
		return ValueFilter{}, nil
	}
}

// Apply narrows q to the filter's rows.
func (f ValueFilter) Apply(q Query) Query {
	if f.Active() {
		q.GroupBy, q.Route, q.Method, q.StatusMin, q.StatusMax = f.Kind, f.Value, "", 0, 0
	}
	return q
}

// Unlisted counts the window's requests whose country or consumer was not
// kept. The writer keeps the RequestAnalyticsRollupDimensionsMax busiest
// values of a minute and folds the rest, so a filtered count can be short by
// at most this many.
func (f ValueFilter) Unlisted(ctx context.Context, reader Reader, q Query) (int64, error) {
	if !f.Active() {
		return 0, nil
	}
	q = f.Apply(q)
	q.Route, q.Hourly, q.Limit = OtherDimension, false, 0
	groups, err := Read(ctx, reader, q)
	if err != nil {
		return 0, err
	}
	return Summary(groups).Requests, nil
}
