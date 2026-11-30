package apidserver

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/promql"
)

func TestCacheCutoverActivityKeepsUnknownSeparateFromZero(t *testing.T) {
	sample := func(key string, value float64) promql.VectorSample {
		return promql.VectorSample{Labels: map[string]string{"outcome": key}, Value: value}
	}
	if got := summarizeCacheCutoverActivity([]promql.VectorSample{sample("eligible", 4), sample("hit", 3)}); got.State != "unavailable" {
		t.Fatalf("incomplete counters yielded a measured result: %+v", got)
	}
	got := summarizeCacheCutoverActivity([]promql.VectorSample{sample("eligible", 4), sample("hit", 3), sample("wake", 0)})
	if got.State != "estimated" || got.EligibleGETs != 4 || got.FreshHits != 3 || got.AppWakes != 0 {
		t.Fatalf("measured zero was lost: %+v", got)
	}
}
