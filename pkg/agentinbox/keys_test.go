package agentinbox

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestReplyKeyMatchesRAPWireID(t *testing.T) {
	for _, tc := range []struct {
		call   string
		digest bool
	}{
		{"id:1", false},
		{strings.Repeat("x", api.AgentCallbackMessageIDMaxBytes-len(ResultPrefix)), false},
		{strings.Repeat("x", api.AgentCallbackMessageIDMaxBytes-len(ResultPrefix)+1), true},
		{"has spaces", true},
		{"unicode-π", true},
	} {
		key := ReplyKey("worker:one", tc.call)
		thread, suffix, digest := SplitReplyKey(key)
		if thread != "worker:one" || digest != tc.digest || !ValidID(ResultPrefix+suffix, api.AgentCallbackMessageIDMaxBytes) {
			t.Errorf("invalid reply route for %q: %q", tc.call, key)
		}
		if !digest && tc.call != suffix {
			t.Errorf("literal %q became %q", tc.call, suffix)
		}
		if key != ReplyKey(thread, suffix) {
			t.Errorf("literal and wire key differ for %q", tc.call)
		}
	}
	for _, key := range []string{"", "callback:a:evt-1", "other:a:rap-tool-result-b", "callback::rap-tool-result-1"} {
		if thread, _, _ := SplitReplyKey(key); thread != "" {
			t.Errorf("unexpected route for %q", key)
		}
	}
}
