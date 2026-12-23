package aitasks

import (
	"math"
	"math/big"
)

// Money in reports is integer millicents (CLAUDE.md: no floats near money).
// Means and differences of means are computed exactly from the integer
// totals and rounded half away from zero only at the end. Confidence
// intervals need a square root: the radius is computed in floating point
// from the variance estimators and rounded up to whole millicents, so an
// interval is never narrower than the statistics allow.

// perUnit is spend/n rounded to whole millicents.
func perUnit(spend int64, n int) int64 {
	return roundedQuo(big.NewInt(spend), big.NewInt(int64(n)))
}

// meanDifference is spendA/nA - spendB/nB rounded to whole millicents,
// computed as (spendA*nB - spendB*nA)/(nA*nB).
func meanDifference(spendA int64, nA int, spendB int64, nB int) int64 {
	a, b := big.NewInt(int64(nA)), big.NewInt(int64(nB))
	num := new(big.Int).Sub(new(big.Int).Mul(big.NewInt(spendA), b), new(big.Int).Mul(big.NewInt(spendB), a))
	return roundedQuo(num, new(big.Int).Mul(a, b))
}

// roundedQuo divides, rounding half away from zero; den must be positive.
func roundedQuo(num, den *big.Int) int64 {
	q, r := new(big.Int).QuoRem(num, den, new(big.Int))
	twice := new(big.Int).Mul(new(big.Int).Abs(r), big.NewInt(2))
	if twice.Cmp(den) >= 0 {
		if num.Sign() < 0 {
			q.Sub(q, big.NewInt(1))
		} else {
			q.Add(q, big.NewInt(1))
		}
	}
	if !q.IsInt64() {
		if q.Sign() < 0 {
			return math.MinInt64
		}
		return math.MaxInt64
	}
	return q.Int64()
}

// radiusMillicents is a 95% interval radius from a variance in squared
// millicents, rounded up to whole millicents.
func radiusMillicents(variance float64) int64 {
	r := math.Ceil(1.96 * math.Sqrt(max(0, variance)))
	if r >= math.MaxInt64/2 {
		return math.MaxInt64 / 2
	}
	return int64(r)
}
