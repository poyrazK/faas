package agents_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
)

func TestAgentToolObservability(t *testing.T) {
	f, _, runs := newRunFixture(t)
	reg := prometheus.NewRegistry()
	f.h.ToolMetrics = agents.NewToolMetrics(reg, "test")
	var buf bytes.Buffer
	f.h.Log = slog.New(slog.NewJSONHandler(&buf, nil))
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	caller := keyCaller(callbackAccount)
	inv := runInvocation(token, "t-1", "private-id", map[string]any{"agent": "reviewer", "prompt": "private-prompt"})
	if code := f.invokeAs(t, inv, &caller); code != 200 {
		t.Fatal(code)
	}
	end := runEnd("private-run", "t-1", "private-id", f.now)
	end.Result = json.RawMessage(`{"secret":"private-result"}`)
	runs.ends = append(runs.ends, end)
	f.h.Inbox = failingInbox{f.inbox}
	if _, err := f.h.DeliverRunCallbacks(t.Context()); err == nil {
		t.Fatal("expected a retryable failure")
	}
	f.h.Inbox = f.inbox
	if n, err := f.h.DeliverRunCallbacks(t.Context()); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	inv["operation"] = "private-untrusted-tool"
	inv["id"] = "private-other"
	if code := f.invoke(t, inv); code != 200 {
		t.Fatal(code)
	}
	inv["group_id"] = "private-different-thread"
	if code := f.invoke(t, inv); code != 403 {
		t.Fatal(code)
	}
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	observed := map[string]float64{}
	for _, family := range families {
		for _, m := range family.Metric {
			var tool, outcome string
			for _, label := range m.Label {
				switch label.GetName() {
				case "tool":
					tool = label.GetValue()
				case "outcome":
					outcome = label.GetValue()
				default:
					t.Fatal(label.GetName())
				}
			}
			switch family.GetName() {
			case "test_agent_tool_in_flight":
				if m.Gauge.GetValue() != 0 {
					t.Fatal("leaked dispatch")
				}
			case "test_agent_tool_dispatch_seconds":
				if m.Histogram.GetSampleCount() == 0 {
					t.Fatal("missing duration")
				}
			default:
				observed[tool+"/"+outcome] += m.Counter.GetValue()
			}
		}
	}
	for _, key := range []string{"gregale_run/deferred", "gregale_run/error", "gregale_run/published", "unknown/answered", "unknown/rejected"} {
		if observed[key] != 1 {
			t.Fatal(key, observed)
		}
	}
	raw := buf.String()
	for _, bad := range []string{"private-", token, callbackAccount, "connection refused", "ep-1"} {
		if strings.Contains(raw, bad) || strings.Contains(fmt.Sprint(families), bad) {
			t.Fatal("sensitive or unbounded telemetry")
		}
	}
	var key string
	events := 0
	for _, line := range bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n")) {
		var record map[string]any
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatal(err)
		}
		if record["tool"] != "gregale_run" {
			continue
		}
		k, _ := record["call_key"].(string)
		if len(k) != 32 || key != "" && key != k {
			t.Fatal("correlation lost across background retries")
		}
		key = k
		events++
	}
	if events != 3 {
		t.Fatal(events)
	}
}

func TestAgentToolQueueOutcomes(t *testing.T) {
	f, _ := newAgentQueueFixture(t)
	var buf bytes.Buffer
	f.h.Log = slog.New(slog.NewJSONHandler(&buf, nil))
	queueResult(t, f.call(t, "producer", "enqueue", "post", map[string]any{"queue": "jobs", "payload": "hidden-text", "result_schema": true}), "queued")
	c := publicationClaim(t, f, "worker", "claim")
	ref := publicationArgs(c.ClaimID)
	queueResult(t, f.call(t, "worker", "complete_work", "bad", ref), "invalid")
	ref["result"] = "hidden-output"
	queueResult(t, f.call(t, "worker", "complete_work", "correct", ref), "completed")
	for _, status := range []string{"queued", "claimed", "invalid", "completed"} {
		if !strings.Contains(buf.String(), `"outcome":"`+status+`"`) {
			t.Fatal(status)
		}
	}
	if strings.Contains(buf.String(), c.ClaimID) || strings.Contains(buf.String(), "hidden-") {
		t.Fatal("claim or content leaked")
	}
}
