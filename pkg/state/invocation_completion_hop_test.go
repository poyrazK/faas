package state

import (
	"encoding/json"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// A completion is one async hop past the invocation it reports on, so a
// completion handler that sends again with onComplete reaches the hop limit
// instead of looping at hop 1. It is capped at the limit so the last allowed
// hop's completion is still delivered; what it starts is past the limit.
func TestInvocationCompletionCountsAsyncHop(t *testing.T) {
	for _, tc := range []struct {
		name    string
		headers string
		want    int
	}{
		{"no hop counts as 1", `{}`, 2},
		{"forwarded hop", `{"X-Gregale-Async-Hop":"5"}`, 6},
		{"one below the limit", `{"X-Gregale-Async-Hop":"15"}`, 16},
		{"at the limit is still delivered", `{"X-Gregale-Async-Hop":"16"}`, 16},
		{"never past the limit", `{"X-Gregale-Async-Hop":"17"}`, 16},
	} {
		t.Run(tc.name, func(t *testing.T) {
			done := Invocation{ID: "inv-1", AppID: "callee", AccountID: "acct", State: InvocationCompleted, Headers: json.RawMessage(tc.headers)}
			completion, ok, err := invocationCompletion(done, InvocationSend{OnCompleteAppID: "caller"})
			if err != nil || !ok {
				t.Fatalf("invocationCompletion = %v, %v", ok, err)
			}
			if got := api.AsyncHopFromHeaders(completion.Headers); got != tc.want {
				t.Fatalf("completion hop = %d, want %d (headers %s)", got, tc.want, completion.Headers)
			}
		})
	}
}
