package main_test

// adr: 20261206152828 §3, §6 — `gregale sandbox browser respond` sends a
// snapshot carrying the answer and prints the dialog it answered; a bad
// answer is refused before any request.

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

func TestSandboxBrowserRespond(t *testing.T) {
	f := &fakeCaptureAPI{}
	f.serve(t)
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox-browser", "respond", "sbx-1", "accept", "--text", "Ada"})
	restore()
	if code != 0 || len(f.reqs) != 1 {
		t.Fatalf("respond = %d, %d requests", code, len(f.reqs))
	}
	req := f.reqs[0]
	if req.Kind != "snapshot" || req.Dialog == nil || !req.Dialog.Accept || req.Dialog.Text != "Ada" {
		t.Fatalf("request = %+v %+v", req, req.Dialog)
	}
	if got := strings.TrimSpace(out.String()); got != `prompt "Name?": accepted by action (tab 1)` {
		t.Fatalf("printed %q", got)
	}
	for _, args := range [][]string{
		{"sandbox-browser", "respond", "sbx-1", "maybe"},
		{"sandbox-browser", "respond", "sbx-1", "dismiss", "--text", "x"},
		{"sandbox-browser", "respond", "sbx-1"},
	} {
		if code := main.Run(args); code == 0 {
			t.Errorf("%q = 0, want a refusal", args)
		}
	}
	if len(f.reqs) != 1 {
		t.Fatalf("a refused answer still sent %d requests", len(f.reqs)-1)
	}
}
