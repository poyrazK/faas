package mcpmanagement

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
)

func TestAgentWorkflowCatalogStability(t *testing.T) {
	// Compare equivalent connections, never different grants. Keep the order
	// the SDK sent so a map iteration or a per-session field fails this test.
	for _, hosted := range []bool{false, true} {
		for _, set := range []string{ToolsetCore, ToolsetAll} {
			first := mustJSON(t, connectionCatalog(t, []string{set}, hosted))
			next := mustJSON(t, connectionCatalog(t, []string{set}, hosted))
			if !slices.Equal(first, next) {
				t.Errorf("catalog changed across connections: hosted=%t set=%s", hosted, set)
			}
		}
	}
	var digest string
	for _, task := range agentExercises {
		t.Run(task.name, func(t *testing.T) {
			at := time.Now().Add(-time.Minute)
			s, run := newAgentExerciseAt(t, task, at)
			cs, ctx := connectTestMCPServer(t, s, "2026-07-28")
			a := catalogWorkflowAgent(t, cs, ctx)
			if !strings.Contains(run.brief, task.goal) || strings.Contains(a.tools[finishEval].Description, task.goal) {
				t.Fatal("expected the assignment only in the public brief")
			}
			if run.incident != nil && !strings.Contains(run.brief, string(mustJSON(t, run.incident.selection()))) {
				t.Fatal("external task lost its pinned incident selection")
			}
			if run.score.CatalogSHA256 == "" || (digest != "" && digest != run.score.CatalogSHA256) {
				t.Fatalf("expected one invariant external-task catalog, got %s", run.score.CatalogSHA256)
			}
			digest = run.score.CatalogSHA256
		})
	}
}

// Count both representations of each tool result, including expected errors.
// The grading tool itself is deliberately excluded from both measurements.
func TestAgentWorkflowPayloads(t *testing.T) {
	measure := func(t *testing.T, task agentExercise, compact bool) agentScore {
		t.Helper()
		s, run := newAgentExercise(t, task)
		cs, ctx := connectTestMCPServer(t, s, "2026-07-28")
		a := catalogWorkflowAgent(t, cs, ctx)
		if !strings.Contains(a.tools[finishEval].Description, run.brief) {
			t.Fatal("missing assignment in the default grader")
		}
		var selection map[string]any
		if run.incident != nil {
			selection = run.incident.selection()
		}
		claim := referenceExercise(t, a, task.name, selection, compact)
		raw := a.call(finishEval, map[string]any{"outcome": claim}, false)
		var score agentScore
		if err := json.Unmarshal(mustJSON(t, raw), &score); err != nil || !score.Passed {
			t.Fatalf("compact=%t: %v %+v", compact, err, score)
		}
		return score
	}
	var total, reduced, measured int
	for _, task := range agentExercises {
		t.Run(task.name, func(t *testing.T) {
			full, small := measure(t, task, false), measure(t, task, true)
			if full.CompactReplies != 0 || small.CompactReplies != 1 || small.Outcome != full.Outcome ||
				!slices.Equal(full.Trace, small.Trace) || full.Writes != small.Writes {
				t.Fatalf("changed workflow: %+v / %+v", full, small)
			}
			if full.CatalogBytes != small.CatalogBytes || small.CatalogBytes < 1 || small.CatalogBytes > 26<<10 {
				t.Fatalf("13-tool fixture catalog: %d bytes (full %d)", small.CatalogBytes, full.CatalogBytes)
			}
			if small.ReplyBytes < 1 || small.ReplyBytes >= full.ReplyBytes {
				t.Fatalf("reply bytes: full=%d compact=%d", full.ReplyBytes, small.ReplyBytes)
			}
			total += full.ReplyBytes
			reduced += small.ReplyBytes
			measured++
			t.Logf("catalog=%d replies full=%d compact=%d", small.CatalogBytes, full.ReplyBytes, small.ReplyBytes)
		})
	}
	if measured == len(agentExercises) && reduced*10 > total*9 {
		t.Errorf("expected at least 10%% smaller replies, full=%d compact=%d", total, reduced)
	}
}

func TestAgentWorkflowCompactPreflight(t *testing.T) {
	s, _ := newAgentExercise(t, agentExercise{name: "stage", budget: 4})
	cs, ctx := connectTestMCPServer(t, s, "2026-07-28")
	args := map[string]any{"app": "alpha", "image": testImage}
	full := callTool(t, ctx, cs, "gregale_preflight", args, false)
	args["compact"] = true
	small := callTool(t, ctx, cs, "gregale_preflight", args, false)
	if full["compact"] != nil || !decodeField[bool](t, small, "compact") ||
		string(full["deployment_readiness"]) != string(small["deployment_readiness"]) {
		t.Fatal("compact view changed deployment assessment or pinned review")
	}
	expanded := map[string]preflightCheck{}
	for status, checks := range decodeField[map[string]map[string]string](t, small, "checks") {
		for name, reason := range checks {
			expanded[name] = preflightCheck{status, reason}
		}
	}
	if !reflect.DeepEqual(expanded, decodeField[map[string]preflightCheck](t, full, "checks")) {
		t.Fatal("compact preflight dropped a check or changed a reason")
	}
}

func TestAgentWorkflowCompactEvidence(t *testing.T) {
	bundle := &scopedIncidentBundle{
		Health:               incidentBundleSection{Status: "ok", Result: json.RawMessage(`{"details":true}`)},
		Evidence:             incidentBundleSection{Status: "ok", Result: json.RawMessage(`{"details":true}`)},
		VerificationBaseline: &recoveryBaseline{Latency: &recoveryLatencyBaseline{}},
		Route: &RouteIncident{Latency: &RouteLatencyIncident{
			Sample: &RouteLatencyRequest{}, Comparison: &RouteLatencyRequestComparison{
				Status: "available", Dependency: &RouteLatencyDependencyTiming{SlowMS: 500, FasterMS: 20},
			},
		}},
	}
	bundle.Diagnosis = diagnoseIncident(bundle)
	before := mustJSON(t, bundle.VerificationBaseline)
	bundle.compactDiagnosis()
	if !bundle.Compact || bundle.Health.Result != nil || bundle.Evidence.Result != nil || bundle.Route.Latency.Sample != nil ||
		string(before) != string(mustJSON(t, bundle.VerificationBaseline)) {
		t.Fatal("projection changed recovery inputs or left raw details")
	}
	var root any
	if err := json.Unmarshal(mustJSON(t, bundle), &root); err != nil {
		t.Fatal(err)
	}
	for _, path := range bundle.Diagnosis.Evidence {
		ref := root
		for _, key := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
			obj, _ := ref.(map[string]any)
			ref = obj[key]
		}
		if ref == nil {
			t.Fatalf("missing evidence %s", path)
		}
	}
}

func TestAgentWorkflowRecoveryInputSchema(t *testing.T) {
	checkSharedInputs[verifyRecoveryArgs](t, 3)
	checkSharedInputs[previewArgs](t, 1)
}

func checkSharedInputs[In any](t *testing.T, definitions int) {
	t.Helper()
	// Inline the shared definitions and compare every constraint, including
	// nullable samples, with the original SDK-generated schema.
	original, err := jsonschema.For[In](&jsonschema.ForOptions{TypeSchemas: toolInputTypeSchemas})
	if err != nil {
		t.Fatal(err)
	}
	actual := toolInputSchema[In]()
	if len(actual.Defs) != definitions || len(mustJSON(t, actual)) >= len(mustJSON(t, original)) {
		t.Fatalf("expected smaller input schema for %T", *new(In))
	}
	if _, err := actual.Resolve(nil); err != nil {
		t.Fatal(err)
	}
	var expand func(*jsonschema.Schema) *jsonschema.Schema
	expand = func(node *jsonschema.Schema) *jsonschema.Schema {
		if node.Ref != "" {
			return actual.Defs[strings.TrimPrefix(node.Ref, "#/$defs/")]
		}
		for key, child := range node.Properties {
			node.Properties[key] = expand(child)
		}
		return node
	}
	// Preserve the SDK's non-serialized PropertyOrder when expanding refs.
	copySchema := actual.CloneSchemas()
	copySchema.Defs = nil
	if string(mustJSON(t, expand(copySchema))) != string(mustJSON(t, original)) {
		t.Fatal("schema constraints changed")
	}
}
