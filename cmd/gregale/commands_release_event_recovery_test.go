package main_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

func TestReleaseEventRecoveryCLI(t *testing.T) {
	const deployment = "b9effd3d-1b32-400e-8ffd-5c1a678d720c"
	const path = "/v1/deployments/" + deployment + "/event-recovery"
	t.Run("help", func(t *testing.T) {
		for _, subcommand := range []struct {
			name string
			want []string
		}{
			{"list", []string{"--subscription-id", "--after", "--executions"}},
			{"apply", []string{"--selection", "--yes", "--idempotency-key", "--executions"}},
		} {
			code, stdout, stderr := runCLI(t, "release", "event-recovery", subcommand.name, "--help")
			if code != 0 || !strings.Contains(stdout, "gregale release event-recovery "+subcommand.name) {
				t.Fatalf("%s help exit=%d stdout=%q stderr=%q", subcommand.name, code, stdout, stderr)
			}
			for _, flag := range subcommand.want {
				if !strings.Contains(stdout, flag) {
					t.Errorf("%s help is missing %s", subcommand.name, flag)
				}
			}
		}
	})
	t.Run("preview", func(t *testing.T) {
		main.ResetJSONOut(t)
		fake := main.AuthedFakeAPI(t, `{"deployment_id":"r7","restored_deployment_id":"r6","subscription_id":"s1","examined_count":3,"skipped":{"filtered":1,"already_captured":1},"retention_gap":true,"receipts":[{"event_id":"invoice-150","receipt_url":"/v1/events/receipt?source=billing.us&id=invoice-150"}],"selection":"rer1.sample","next_cursor":"rer1.next"}`, http.StatusOK)
		stdout, restore := main.SwapStdout(t)
		defer restore()
		for _, verb := range []string{"list", "preview"} {
			if code := main.Run([]string{"release", "event-recovery", verb, deployment, "--after", "rer1.prev", "--limit", "3"}); code != 0 {
				t.Fatalf("%s exit %d", verb, code)
			}
		}
		query, _ := url.ParseQuery(*fake.SawQuery())
		if *fake.SawMethod() != "GET" || *fake.SawPath() != path || query.Get("after") != "rer1.prev" || query.Get("limit") != "3" {
			t.Fatalf("request %s %s?%s", *fake.SawMethod(), *fake.SawPath(), *fake.SawQuery())
		}
		for _, want := range []string{"1 confirmed receipts out of 3", "invoice-150", "retained history", "Selection rer1.sample", "Next page --after rer1.next"} {
			if !strings.Contains(stdout.String(), want) {
				t.Fatalf("missing %q in %s", want, stdout)
			}
		}
	})
	t.Run("approval", func(t *testing.T) {
		main.ResetJSONOut(t)
		fake := main.AuthedFakeAPI(t, `{"id":"backfill-job","state":"running"}`, http.StatusAccepted)
		args := []string{"release", "event-recovery", "apply", deployment, "--selection", "rer1.sample"}
		if code, _ := main.RunWithStderr(t, func() int { return main.Run(args) }); code != 1 || *fake.SawPath() != "" {
			t.Fatalf("unconfirmed request exit=%d path=%s", code, *fake.SawPath())
		}
		stdout, restore := main.SwapStdout(t)
		defer restore()
		approved := append(args, "--yes")
		if code := main.Run(approved); code != 0 || *fake.SawMethod() != "POST" || *fake.SawPath() != path ||
			!strings.Contains(stdout.String(), "backfill-job") {
			t.Fatalf("approved request exit=%d method=%s path=%s output=%s", code, *fake.SawMethod(), *fake.SawPath(), stdout)
		}
		key := fake.SawHeader().Get("Idempotency-Key")
		if code := main.Run(approved); code != 0 || key == "" || fake.SawHeader().Get("Idempotency-Key") != key {
			t.Fatalf("repeat approval exit=%d key=%q first key=%q", code, fake.SawHeader().Get("Idempotency-Key"), key)
		}
		if code := main.Run(append(approved, "--idempotency-key", "new-approval")); code != 0 || fake.SawHeader().Get("Idempotency-Key") != "new-approval" {
			t.Fatalf("separate approval exit=%d key=%q", code, fake.SawHeader().Get("Idempotency-Key"))
		}
	})
	t.Run("approved handler replay", func(t *testing.T) {
		main.ResetJSONOut(t)
		fake := main.AuthedFakeAPI(t, `{"id":"execution-job","state":"running","selected_count":1}`, http.StatusAccepted)
		args := []string{"release", "event-recovery", "apply", deployment, "--executions", "--selection", "ree1.sample"}
		if code, _ := main.RunWithStderr(t, func() int { return main.Run(args) }); code != 1 || *fake.SawPath() != "" {
			t.Fatalf("unconfirmed replay exit=%d path=%s", code, *fake.SawPath())
		}
		stdout, restore := main.SwapStdout(t)
		defer restore()
		if code := main.Run(append(args, "--yes")); code != 0 || *fake.SawMethod() != "POST" || *fake.SawPath() != path+"/executions" ||
			!strings.Contains(stdout.String(), "execution-job") {
			t.Fatalf("approved replay exit=%d method=%s path=%s output=%s", code, *fake.SawMethod(), *fake.SawPath(), stdout)
		}
	})
	t.Run("verification in release status", func(t *testing.T) {
		main.ResetJSONOut(t)
		fake := main.AuthedFakeAPI(t, `{"kind":"deployment","name":"r7","event_recovery":{"jobs":[{"job_id":"backfill-job","state":"completed","selected_count":4,"execution":{"tracked_count":4,"retrying":1,"succeeded":1,"dead_lettered":1,"unknown":1}}]}}`, http.StatusOK)
		stdout, restore := main.SwapStdout(t)
		defer restore()
		if code := main.Run([]string{"release", "status", deployment}); code != 0 || *fake.SawPath() != "/v1/deployments/"+deployment+"/status" {
			t.Fatalf("release status exit=%d path=%s output=%s", code, *fake.SawPath(), stdout)
		}
		for _, text := range []string{"1 pending", "1 succeeded", "1 dead-lettered", "1 unknown", "gregale event backfill items backfill-job"} {
			if !strings.Contains(stdout.String(), text) {
				t.Errorf("missing %q in %s", text, stdout)
			}
		}
	})
	t.Run("backfill handler and invocation", func(t *testing.T) {
		main.ResetJSONOut(t)
		const job = "b10b0673-2c95-45ec-984d-a3096c5ce719"
		fake := main.AuthedFakeAPI(t, `{"job_id":"`+job+`","items":[{"event_id":"invoice-150","state":"enqueued","invocation_id":"fixture-invocation","replay_generation":0,"execution":{"state":"dead_lettered","attempts":1,"source":"recovery_result"},"attempt_history_url":"/v1/events/receipt/attempts"}]}`, http.StatusOK)
		stdout, restore := main.SwapStdout(t)
		defer restore()
		if code := main.Run([]string{"event", "backfill", "items", job}); code != 0 || *fake.SawPath() != "/v1/event-replays/"+job+"/items" {
			t.Fatalf("backfill items exit=%d path=%s output=%s", code, *fake.SawPath(), stdout)
		}
		for _, text := range []string{"Handler dead_lettered", "fixture-invocation", "generation 0", "/v1/events/receipt/attempts"} {
			if !strings.Contains(stdout.String(), text) {
				t.Errorf("missing %q in %s", text, stdout)
			}
		}
	})
}
