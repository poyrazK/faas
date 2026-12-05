package main_test

import (
	"net/http"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

func TestReleaseEventExecutionWatchCLI(t *testing.T) {
	for _, command := range []string{"status", "timeline"} {
		t.Run(command, func(t *testing.T) {
			main.ResetJSONOut(t)
			main.AuthedFakeAPI(t, `{"deployment_id":"r7","kind":"deployment","name":"r7","event_execution_watch":{"status":"exceeded","reason":"failure_budget_exceeded","min_events":2,"confirmed_events":2,"failed_events":1,"succeeded":1,"retried":1,"unknown":1,"confirmed_terminal_events":2,"terminal_failed_events":1,"max_terminal_failed_events":0,"rollback":{"status":"blocked","code":"rollback_deployment_changed"},"examples":[{"receipt_url":"/v1/events/receipt?source=billing.us&id=invoice-150"}]}}`, http.StatusOK)
			stdout, restore := main.SwapStdout(t)
			defer restore()
			if code := main.Run([]string{"release", command, "b9effd3d-1b32-400e-8ffd-5c1a678d720c"}); code != 0 {
				t.Fatalf("exit = %d, output = %s", code, stdout)
			}
			for _, want := range []string{"Event execution watch exceeded", "Confirmed events 2", "failed events 1", "1 retried", "1 unknown", "terminal failures 1 (rollback budget 0)", "Event handler rollback blocked (rollback_deployment_changed)", "invoice-150"} {
				if !strings.Contains(stdout.String(), want) {
					t.Errorf("missing %q in %s", want, stdout)
				}
			}
		})
	}
}
