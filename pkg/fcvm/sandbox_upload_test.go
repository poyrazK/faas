// adr: 20270101090000 §3 — a live change of the limit keeps the count, one
// that changes nothing touches nothing, and a namespace from before the count
// gets it.
package fcvm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/netns"
)

func TestSandboxUploadUpdate(t *testing.T) {
	web := netns.Config{Netns: "ns", Tap: "tap0", SandboxWeb: true}
	plain := web
	plain.SandboxWeb = false
	for name, tc := range map[string]struct {
		nc     netns.Config
		have   netns.SandboxUpload
		found  bool
		err    error
		update SandboxNetworkUpdate
		// want are parts of the commands; none wants no command.
		want []string
	}{
		"not asked":        {nc: web, found: true, update: SandboxNetworkUpdate{UploadLimitBytes: 9}},
		"not web":          {nc: plain, update: SandboxNetworkUpdate{CountUpload: true, UploadLimitBytes: 9}},
		"same limit":       {nc: web, found: true, have: netns.SandboxUpload{SentBytes: 5, LimitBytes: 9}, update: SandboxNetworkUpdate{CountUpload: true, UploadLimitBytes: 9}},
		"raised":           {nc: web, found: true, have: netns.SandboxUpload{SentBytes: 5, LimitBytes: 9}, update: SandboxNetworkUpdate{CountUpload: true, UploadLimitBytes: 20}, want: []string{"flush chain", "delete quota", "over 20 bytes used 5 bytes"}},
		"lifted":           {nc: web, found: true, have: netns.SandboxUpload{SentBytes: 5, LimitBytes: 9}, update: SandboxNetworkUpdate{CountUpload: true}, want: []string{"flush chain", "delete quota"}},
		"first limit":      {nc: web, found: true, have: netns.SandboxUpload{SentBytes: 5}, update: SandboxNetworkUpdate{CountUpload: true, UploadLimitBytes: 20}, want: []string{"flush chain", "used 5 bytes"}},
		"older namespace":  {nc: web, update: SandboxNetworkUpdate{CountUpload: true, UploadLimitBytes: 20}, want: []string{"add table inet faas_upload", "over 20 bytes used 0 bytes"}},
		"unreadable count": {nc: web, err: errors.New("nft"), update: SandboxNetworkUpdate{CountUpload: true, UploadLimitBytes: 20}},
	} {
		m := &Manager{sandboxUploadRead: func(context.Context, string) (netns.SandboxUpload, bool, error) { return tc.have, tc.found, tc.err }}
		cmds, err := m.sandboxUploadUpdate(t.Context(), tc.nc, tc.update)
		if !errors.Is(err, tc.err) {
			t.Errorf("%s: err %v, want %v", name, err, tc.err)
		}
		got := fmt.Sprint(cmds)
		if len(tc.want) == 0 && len(cmds) != 0 {
			t.Errorf("%s: ran %s", name, got)
		}
		for _, part := range tc.want {
			if !strings.Contains(got, part) {
				t.Errorf("%s: %s lacks %q", name, got, part)
			}
		}
		if strings.Contains(got, "delete quota") != (tc.have.LimitBytes > 0 && len(tc.want) > 0) {
			t.Errorf("%s: deletes a quota that is not there, or keeps one: %s", name, got)
		}
	}
}
