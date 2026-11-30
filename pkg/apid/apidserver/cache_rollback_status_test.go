package apidserver

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/promql"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestRollbackFirstFreshHitExcludesEarlierActivation(t *testing.T) {
	cutover := time.Unix(1795956000, 0).UTC()
	p := state.ResponseCachePublication{AppID: "app", Host: "example.com", RuleID: "rule", TargetDeploymentID: "release", CutoverAt: cutover}
	hit := cutover.Add(2400 * time.Millisecond)
	end := cutover.Add(time.Minute)
	monitor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query().Get("query")
		if !strings.Contains(query, `deployment=~"release",host="example.com",rule=~"rule"`) ||
			!strings.Contains(query, ">= 1795956000.000000") {
			t.Errorf("query used a different activation: %q", query)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[%d,"%d.%03d"]}]}}`,
			end.Unix(), hit.Unix(), hit.Nanosecond()/int(time.Millisecond))
	}))
	defer monitor.Close()
	s := &server{promqlClient: promql.NewClient(monitor.URL, monitor.Client())}
	if status, ms := s.rollbackFirstFreshHit(t.Context(), p, cutover.Add(time.Minute)); status != "collecting" || ms != nil {
		t.Fatalf("result before collection ends = %s, %v", status, ms)
	}
	if status, ms := s.rollbackFirstFreshHit(t.Context(), p, cutover.Add(2*time.Minute)); status != "observed" || ms == nil || *ms != 2400 {
		t.Fatalf("observed result = %s, %v", status, ms)
	}
}
