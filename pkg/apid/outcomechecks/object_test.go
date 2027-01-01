// adr: 20261225110748
package outcomechecks

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/outcomecheck"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestObjectVerdicts(t *testing.T) {
	const key = "daily/alice.csv"
	started := time.Date(2026, 12, 26, 8, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		found   *outcomecheck.Object
		err     error
		last    bool
		want    agentstore.OutcomeCheckVerdict
		message string
	}{
		"holds":           {found: &outcomecheck.Object{SizeBytes: 9, WrittenAt: started.Add(time.Minute)}, want: agentstore.OutcomeCheckVerdict{State: "passed"}},
		"not yet":         {want: agentstore.OutcomeCheckVerdict{State: "pending", Code: "not_met", Retry: 5 * time.Second}, message: "holds no object with this key"},
		"not in time":     {last: true, want: agentstore.OutcomeCheckVerdict{State: "failed", Code: "not_met"}, message: "holds no object with this key"},
		"yesterday's":     {found: &outcomecheck.Object{SizeBytes: 9, WrittenAt: started.Add(-time.Hour)}, last: true, want: agentstore.OutcomeCheckVerdict{State: "failed", Code: "not_met"}, message: "before the run started"},
		"no such bucket":  {err: state.ErrNotFound, want: agentstore.OutcomeCheckVerdict{State: "failed", Code: "bucket_not_found"}, message: `no production bucket named "reports"`},
		"provider is out": {err: errors.New("get https://private.test/" + key), last: true, want: agentstore.OutcomeCheckVerdict{State: "pending", Code: "check_unavailable", Retry: 5 * time.Second}, message: "the bucket could not be read"},
	} {
		t.Run(name, func(t *testing.T) {
			find := func(_ context.Context, accountID, appID, bucket, got string) (*outcomecheck.Object, error) {
				if accountID != "acct-1" || appID != "app-1" || bucket != "reports" || got != key {
					t.Errorf("looked for %s in %s of %s %s", got, bucket, accountID, appID)
				}
				return tc.found, tc.err
			}
			got := only(t, Worker{Object: &Objects{Find: find}}, agentstore.OutcomeCheckClaim{ID: "check-1", AccountID: "acct-1", AppID: "app-1", Open: 5 * time.Second,
				LastTry: tc.last, Params: []string{key, started.Format(time.RFC3339Nano)},
				Check: api.AgentOutcomeCheck{Name: "uploaded", WithinSec: 60, Object: &api.AgentOutcomeObjectCheck{Bucket: "reports", Key: "daily/{{inputs.name}}.csv", MinBytes: 1}}})
			if !strings.Contains(got.Message, tc.message) || strings.Contains(got.Message, "alice") {
				t.Errorf("message %q, want %q without the key", got.Message, tc.message)
			}
			got.Message = ""
			if got != tc.want {
				t.Errorf("verdict %+v, want %+v", got, tc.want)
			}
		})
	}
}
