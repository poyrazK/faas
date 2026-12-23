package insights

type rateSegment struct {
	eligible, returned, cohortSize int64
}

type rateChange struct {
	contribution, withinSegment, mix float64
}

// weightedRateChange decomposes the change in a segment's contribution to a
// cohort-wide rate using the average of both shares and of both rates.
func weightedRateChange(current, previous rateSegment) rateChange {
	currentShare := float64(current.eligible) / float64(current.cohortSize)
	previousShare := float64(previous.eligible) / float64(previous.cohortSize)
	currentRate := float64(current.returned) / float64(max(1, current.eligible))
	previousRate := float64(previous.returned) / float64(max(1, previous.eligible))
	// A one-sided segment has no measured rate change, so its effect is mix.
	if current.eligible == 0 {
		currentRate = previousRate
	}
	if previous.eligible == 0 {
		previousRate = currentRate
	}
	return rateChange{
		contribution:  currentShare*currentRate - previousShare*previousRate,
		withinSegment: (currentShare + previousShare) / 2 * (currentRate - previousRate),
		mix:           (currentRate + previousRate) / 2 * (currentShare - previousShare),
	}
}
