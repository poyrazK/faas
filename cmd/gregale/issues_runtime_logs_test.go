package main_test

import (
	"bytes"
	"strings"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// ADR-20261215205834: issue detail shows a runtime occurrence's last log
// lines, or says why there are none.
func TestRenderIssueDetailRuntimeLogs(t *testing.T) {
	at := time.Date(2026, 12, 16, 10, 4, 59, 120e6, time.UTC)
	for name, tc := range map[string]struct {
		logs *api.IssueRuntimeLogs
		want string
	}{
		"attached": {&api.IssueRuntimeLogs{Status: api.IssueRuntimeLogsAttached, Lines: []api.IssueRuntimeLogLine{{At: at, Stream: "stderr", Line: "FATAL: heap out of memory"}}},
			"10:04:59.120 stderr FATAL: heap out of memory"},
		"pending": {&api.IssueRuntimeLogs{Status: api.IssueRuntimeLogsPending}, "waiting for the log archive"},
		"none":    {&api.IssueRuntimeLogs{Status: api.IssueRuntimeLogsNone}, "none were archived"},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			main.RenderIssueDetail(&out, api.IssueDetail{Events: []api.IssueOccurrence{{IssueEvent: api.IssueEvent{ExceptionType: "RuntimeOutOfMemory", SourceKind: "runtime"}, RuntimeLogs: tc.logs}}})
			if !strings.Contains(out.String(), tc.want) {
				t.Fatalf("output lacks %q:\n%s", tc.want, out.String())
			}
		})
	}
}
