// adr: 20261224211500 amendment 3
package agentd

import (
	"encoding/json"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSaveSinceCheckout(t *testing.T) {
	const drive = agentrunproto.InputDriveBytes - agentrunproto.InputHeaderBytes
	commit := &agentstore.Checkout{Repository: "acme/app"}
	at := func(bytes int64) *agentstore.CheckoutArchive {
		return &agentstore.CheckoutArchive{SHA256: "ab", Bytes: bytes}
	}
	for name, tc := range map[string]struct {
		claim agentstore.Claim
		keep  bool
		size  int64
		want  bool
		max   int64
	}{
		"a commit":           {agentstore.Claim{Checkout: commit}, true, 1000, true, 128 << 20},
		"a large commit":     {agentstore.Claim{Checkout: commit}, true, drive - 1000, true, 1000}, // both share the next run's drive
		"no room left":       {agentstore.Claim{Checkout: commit}, true, drive, false, 128 << 20},
		"nothing is kept":    {agentstore.Claim{Checkout: commit}, false, 1000, false, 0},
		"files that expire":  {agentstore.Claim{Source: &agentstore.RunSource{}}, true, 1000, false, 128 << 20},
		"after a commit":     {agentstore.Claim{Checkout: commit, Continue: &agentstore.Continuation{Checkout: at(1000)}}, true, 0, true, 128 << 20},
		"after a whole copy": {agentstore.Claim{Checkout: commit, Continue: &agentstore.Continuation{}}, true, 0, false, 128 << 20},
	} {
		var req agentrunproto.Request
		if tc.size > 0 {
			req.Checkout = &agentrunproto.Checkout{SHA256: "ab", Bytes: tc.size}
		}
		if tc.keep {
			req.KeepWorkspace = &agentrunproto.KeepWorkspace{MaxBytes: 128 << 20}
			req.Checkpoints = &agentrunproto.Checkpoints{MaxBytes: 128 << 20}
		}
		from := saveSinceCheckout(tc.claim, &req)
		if (from != nil) != tc.want || (req.Env[agentrunproto.SinceCheckoutEnv] == "1") != tc.want {
			t.Errorf("%s: %+v, env %v", name, from, req.Env)
		}
		if tc.keep && (req.KeepWorkspace.MaxBytes != tc.max || req.Checkpoints.MaxBytes != tc.max) {
			t.Errorf("%s: at most %d and %d bytes, want %d", name, req.KeepWorkspace.MaxBytes, req.Checkpoints.MaxBytes, tc.max)
		}
	}
}

// The replica that takes a run over knows what its saved files start from.
func TestHandoverKeepsTheCheckout(t *testing.T) {
	from := &run{checkout: &agentstore.CheckoutArchive{SHA256: "ab", Bytes: 7}}
	body, err := json.Marshal(from.state())
	if err != nil {
		t.Fatal(err)
	}
	var state handoverState
	if err := json.Unmarshal(body, &state); err != nil {
		t.Fatal(err)
	}
	var to run
	if to.restore(state); to.checkout == nil || *to.checkout != *from.checkout {
		t.Errorf("handed over %+v", to.checkout)
	}
}
