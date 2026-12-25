package runpod

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	gpu "github.com/onebox-faas/faas/pkg/gpuendpoints"
)

const (
	// usageDelay is how old Runpod's figures must be before they count as
	// final. Runpod does not document its delay; the qualification run must
	// confirm this one.
	usageDelay = 5 * time.Minute
	// usageTTL shares one billing call between all endpoints of a sweep.
	usageTTL = 30 * time.Second
)

// usageCache keeps billed milliseconds per UTC hour and Runpod endpoint.
type usageCache struct {
	flight singleflight.Group
	mu     sync.Mutex
	hours  map[time.Time]usageHour
}

type usageHour struct {
	readAt time.Time
	billed map[string]int64
}

// Usage answers for the UTC hour that holds Start, the unit Runpod reports.
func (p *Provider) Usage(ctx context.Context, request gpu.UsageRequest) (gpu.Usage, error) {
	hour := request.Start.UTC().Truncate(time.Hour)
	if request.End.After(hour.Add(time.Hour)) {
		return gpu.Usage{}, errors.New("runpod: usage is read one hour at a time")
	}
	read, err := p.usageHour(ctx, hour)
	if err != nil {
		return gpu.Usage{}, err
	}
	usage := gpu.Usage{CompleteThrough: read.readAt.Add(-usageDelay)}
	for _, id := range request.ResourceIDs {
		usage.GPUMilliseconds += read.billed[id]
	}
	return usage, nil
}

func (p *Provider) usageHour(ctx context.Context, hour time.Time) (usageHour, error) {
	p.usage.mu.Lock()
	cached, ok := p.usage.hours[hour]
	p.usage.mu.Unlock()
	if ok && p.now().Sub(cached.readAt) < usageTTL {
		return cached, nil
	}
	answer := p.usage.flight.DoChan(hour.Format(time.RFC3339), func() (any, error) {
		// Other endpoints wait for this answer too, so one caller's end must
		// not cancel it. The client has its own timeout.
		return p.readUsage(context.WithoutCancel(ctx), hour)
	})
	select {
	case <-ctx.Done():
		return usageHour{}, ctx.Err()
	case result := <-answer:
		if result.Err != nil {
			return usageHour{}, result.Err
		}
		return result.Val.(usageHour), nil
	}
}

func (p *Provider) readUsage(ctx context.Context, hour time.Time) (usageHour, error) {
	read := usageHour{readAt: p.now(), billed: map[string]int64{}}
	var answer struct {
		Records []struct {
			StartTime    time.Time `json:"startTime"`
			ServerlessID string    `json:"serverlessId"`
			TimeBilledMs int64     `json:"timeBilledMs"`
		} `json:"records"`
	}
	end := hour.Add(time.Hour)
	query := url.Values{"bucketSize": {"hour"}, "startTime": {hour.Format(time.RFC3339)}, "endTime": {end.Format(time.RFC3339)}}
	if err := p.do(ctx, call{method: http.MethodGet, path: "/billing/serverless", query: query, into: &answer}); err != nil {
		return usageHour{}, err
	}
	for _, record := range answer.Records {
		if record.StartTime.Before(hour) || !record.StartTime.Before(end) || record.TimeBilledMs < 0 {
			return usageHour{}, errors.New("runpod: a billing record is outside the hour asked for")
		}
		read.billed[record.ServerlessID] += record.TimeBilledMs
	}
	p.usage.mu.Lock()
	defer p.usage.mu.Unlock()
	if p.usage.hours == nil {
		p.usage.hours = map[time.Time]usageHour{}
	}
	for old, entry := range p.usage.hours {
		if read.readAt.Sub(entry.readAt) >= usageTTL {
			delete(p.usage.hours, old)
		}
	}
	p.usage.hours[hour] = read
	return read, nil
}
