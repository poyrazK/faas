package gpuendpoints

import (
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const millisecondsPerHour = 3_600_000

// CustomerRate is the provider's price plus Gregale's markup, in millicents
// per GPU-hour, rounded up.
func CustomerRate(providerRate int64) int64 {
	return ceilDiv(providerRate*(100+api.GPUEndpointMarkupPercent), 100)
}

// Charge prices GPU time at a rate in millicents per GPU-hour, rounded up.
// The usage table's generated columns use the same formula.
func Charge(gpuMilliseconds, rate int64) int64 {
	return ceilDiv(gpuMilliseconds*rate, millisecondsPerHour)
}

func ceilDiv(value, by int64) int64 { return (value + by - 1) / by }

func monthStart(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// UsageRecord is one endpoint's GPU time in one UTC hour, with the prices
// that applied when the hour was first recorded.
type UsageRecord struct {
	EndpointID      string
	Hour            time.Time
	GPUMilliseconds int64
	ProviderRate    int64
	CustomerRate    int64
}
