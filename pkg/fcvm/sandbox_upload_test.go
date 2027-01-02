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
		"not asked":              {nc: web, found: true, update: SandboxNetworkUpdate{UploadLimitBytes: 9}},
		"not web":                {nc: plain, update: SandboxNetworkUpdate{CountUpload: true, UploadLimitBytes: 9}},
		"same limit":             {nc: web, found: true, have: netns.SandboxUpload{SentBytes: 5, LimitBytes: 9}, update: SandboxNetworkUpdate{CountUpload: true, UploadLimitBytes: 9}},
		"raised":                 {nc: web, found: true, have: netns.SandboxUpload{SentBytes: 5, LimitBytes: 9}, update: SandboxNetworkUpdate{CountUpload: true, UploadLimitBytes: 20}, want: []string{"flush chain", "delete quota", "over 20 bytes used 5 bytes"}},
		"lifted":                 {nc: web, found: true, have: netns.SandboxUpload{SentBytes: 5, LimitBytes: 9}, update: SandboxNetworkUpdate{CountUpload: true}, want: []string{"flush chain", "delete quota"}},
		"first limit":            {nc: web, found: true, have: netns.SandboxUpload{SentBytes: 5}, update: SandboxNetworkUpdate{CountUpload: true, UploadLimitBytes: 20}, want: []string{"flush chain", "used 5 bytes"}},
		"older namespace":        {nc: web, update: SandboxNetworkUpdate{CountUpload: true, UploadLimitBytes: 20}, want: []string{"add table inet faas_upload", "over 20 bytes used 0 bytes"}},
		"lifted without a count": {nc: web, found: true, have: netns.SandboxUpload{SentBytes: 5, LimitBytes: 9}, want: []string{"flush chain", "delete quota"}},
		"never counted":          {nc: web},
		"unreadable count":       {nc: web, err: errors.New("nft"), update: SandboxNetworkUpdate{CountUpload: true, UploadLimitBytes: 20}},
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

// A VM from before the count gets it once; one that counts keeps its count.
func TestStartSandboxUpload(t *testing.T) {
	for _, counted := range []bool{false, true} {
		run := &fakeRunner{}
		m := newTestManager(run, &fakeVMM{})
		m.sandboxUploadRead = func(context.Context, string) (netns.SandboxUpload, bool, error) {
			return netns.SandboxUpload{SentBytes: 7}, counted, nil
		}
		m.live["i"] = &Instance{SandboxID: "sb_1", Net: netns.Config{Netns: "ns", Tap: "tap0", SandboxWeb: true}}
		if err := m.StartSandboxUpload(t.Context(), "i", netns.SandboxUpload{SentBytes: 5, LimitBytes: 9}); err != nil {
			t.Fatal(err)
		}
		run.mu.Lock()
		ran := len(run.commands)
		run.mu.Unlock()
		if (ran == 0) != counted {
			t.Errorf("counted %v: ran %d commands", counted, ran)
		}
	}
}

// The count of a capture is read while the namespace is still there, and not
// for one that failed.
func TestParkRunsCapturedBeforeTeardown(t *testing.T) {
	m := newTestManager(&fakeRunner{}, &fakeVMM{})
	if _, err := m.ColdBoot(t.Context(), req("i-captured")); err != nil {
		t.Fatal(err)
	}
	live := false
	if _, err := m.Park(t.Context(), "i-captured", SnapshotSpec{captured: func(context.Context) {
		m.mu.Lock()
		defer m.mu.Unlock()
		live = m.live["i-captured"] != nil
	}}); err != nil {
		t.Fatal(err)
	}
	if !live {
		t.Fatal("captured did not run before the instance was gone")
	}
}
