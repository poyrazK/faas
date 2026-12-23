package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestRollbackLatencyConfirmationStatus(t *testing.T) {
	var out bytes.Buffer
	savedOut, savedJSON := osStdout, jsonOutput
	osStdout, jsonOutput = &out, false
	t.Cleanup(func() { osStdout, jsonOutput = savedOut, savedJSON })

	next := time.Date(2026, 12, 16, 11, 4, 30, 0, time.UTC)
	deadline := next.Add(2 * time.Minute)
	r := api.RollbackOperation{Status: "complete", UndoOnLatencyFailure: true, AutoUndoStatus: "pending",
		AutoUndoCode: "insufficient_latency_requests", AutoUndoNextCheckAt: &next, AutoUndoDeadline: &deadline}
	if code := outputRollbackOperation(r); code != 0 {
		t.Fatalf("status exit %d", code)
	}
	for _, want := range []string{
		"Automatic undo pending (insufficient_latency_requests)",
		"Next confirmation check 2026-12-16T11:04:30Z",
		"Automatic undo deadline 2026-12-16T11:06:30Z",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in %s", want, &out)
		}
	}
	out.Reset()
	jsonOutput = true
	var got api.RollbackOperation
	if code := outputRollbackOperation(r); code != 0 || json.Unmarshal(out.Bytes(), &got) != nil ||
		got.AutoUndoNextCheckAt == nil || !got.AutoUndoNextCheckAt.Equal(next) ||
		got.AutoUndoDeadline == nil || !got.AutoUndoDeadline.Equal(deadline) || got.AutoUndoCode != r.AutoUndoCode {
		t.Fatalf("JSON confirmation status: %s", &out)
	}
}
