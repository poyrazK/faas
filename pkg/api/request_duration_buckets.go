package api

// RequestDurationTopBucketSeconds is the largest finite bucket of
// gateway_request_duration_seconds and its per-deployment sibling. A latency
// quantile at this value means "at least this long": histogram_quantile
// cannot see past the top finite bucket (Hunt 12: 12 s requests read as
// p95=10000.0ms).
const RequestDurationTopBucketSeconds = 10.0

// RequestDurationBuckets returns the finite boundaries for the gateway request
// histograms used by the metrics API and the anomaly evaluator.
func RequestDurationBuckets() []float64 {
	return []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2, 5, RequestDurationTopBucketSeconds}
}
