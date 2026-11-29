package api

// RequestTelemetryLatencyBucketUpperBound quantizes a request latency to a
// bounded histogram representative. The SQL percentile queries treat each
// stored row as Count requests at this representative value. Narrow buckets
// cover normal request latencies; wider buckets keep pathological outliers
// from creating unbounded row cardinality.
//
// The function is monotonic and idempotent at bucket boundaries, which is
// important during rolling upgrades when an already-collapsed row is received
// by a newer gateway publisher.
func RequestTelemetryLatencyBucketUpperBound(latencyMS int) int {
	if latencyMS <= 0 {
		return 0
	}
	width := 5_000
	switch {
	case latencyMS <= 1_000:
		width = 10
	case latencyMS <= 5_000:
		width = 50
	case latencyMS <= 10_000:
		width = 250
	case latencyMS <= 30_000:
		width = 1_000
	}
	rem := latencyMS % width
	if rem == 0 {
		return latencyMS
	}
	// Protect the addition for the theoretical int overflow case. The
	// database/protobuf path already bounds values to int32; returning the
	// original value is least surprising if an int-sized value reaches this
	// helper in a unit test.
	maxInt := int(^uint(0) >> 1)
	if latencyMS > maxInt-(width-rem) {
		return latencyMS
	}
	return latencyMS + (width - rem)
}
