package main_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

const (
	pilotStudy   = "44444444-4444-4444-8444-444444444444"
	pilotTask    = "55555555-5555-4555-8555-555555555555"
	pilotControl = "66666666-6666-4666-8666-666666666666"
	pilotNext    = "77777777-7777-4777-8777-777777777777"
	pilotDeploy  = "88888888-8888-4888-8888-888888888888"
	pilotPrompt  = "99999999-9999-4999-8999-999999999999"
	pilotCanary  = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	pilotToken   = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
)

// pilotServer records each request the CLI sends and answers it from a
// table keyed by "METHOD path".
type pilotServer struct {
	t       *testing.T
	answers map[string]string
	calls   []string
	bodies  map[string]map[string]any
}

func (p *pilotServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key := r.Method + " " + r.URL.Path
	p.calls = append(p.calls, key)
	raw, _ := io.ReadAll(r.Body)
	if len(raw) > 0 {
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			p.t.Errorf("%s: body is not a JSON object: %s", key, raw)
		}
		p.bodies[key] = body
	}
	answer, ok := p.answers[key]
	if !ok {
		p.t.Errorf("unexpected request %s", key)
		http.NotFound(w, r)
		return
	}
	if answer == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if answer == pilotUnavailable {
		http.Error(w, `{"code":"unavailable","title":"unavailable"}`, http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, answer)
}

// pilotUnavailable as an answer makes the server fail the request with 503.
const pilotUnavailable = "!503"

// runPilot runs `gregale ai <args>` against answers and returns the exit
// code, stdout and the server's record.
func runPilot(t *testing.T, answers map[string]string, args ...string) (int, string, *pilotServer) {
	t.Helper()
	main.ResetJSONOut(t)
	server := &pilotServer{t: t, answers: answers, bodies: map[string]map[string]any{}}
	srv := httptest.NewServer(server)
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	var stdout bytes.Buffer
	oldOut := *main.OsStdout
	*main.OsStdout = &stdout
	defer func() { *main.OsStdout = oldOut }()
	code := main.CmdAI(args)
	return code, stdout.String(), server
}

func wantOutput(t *testing.T, out string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

const pilotReport = `{"study":{"id":"` + pilotStudy + `","task_type":"support-reply","control_route":"` + pilotControl + `","candidate_route":"` + pilotNext + `",
"min_completion_percent":80,"min_quality_percent":90,"max_p95_ms":60000,"deadline_minutes":10,"created_at":"2026-12-20T10:00:00Z","routes_current":true},
"as_of":"2026-12-20T11:00:00Z",
"control":{"tasks":3,"completed":2,"failed":1,"completion_percent":66.7,"quality_percent":100,"p95_completion_ms":1200,"gateway_calls":3,"ai_spend_millicents":216,"ai_millicents_per_completion":108},
"candidate":{"tasks":2,"completed":1,"failed":0,"pending":1,"completion_percent":50,"quality_percent":null,"p95_completion_ms":null,"gateway_calls":2,"ai_spend_millicents":144,"ai_millicents_per_completion":null},
"groups":[],"recommendation":{"action":"keep_control","reasons":["insufficient_sample"]}}`

// ADR-20261217222500: `gregale ai studies` creates a study, starts a task,
// reports its outcome once and prints both arms of the report.
func TestAIStudiesCLI(t *testing.T) {
	base := "/v1/apps/shop/ai-task-studies"
	study := `{"id":"` + pilotStudy + `","task_type":"support-reply","control_route":"` + pilotControl + `","candidate_route":"` + pilotNext +
		`","min_completion_percent":80,"min_quality_percent":90,"max_p95_ms":60000,"deadline_minutes":10,"created_at":"2026-12-20T10:00:00Z","routes_current":true}`
	create := []string{"studies", "create", "--app", "shop", "--task-type", "support-reply", "--control", pilotControl, "--candidate", pilotNext,
		"--min-completion", "80", "--min-quality", "90", "--max-p95-ms", "60000", "--deadline-minutes", "10"}

	t.Run("create sends the config", func(t *testing.T) {
		code, out, server := runPilot(t, map[string]string{"POST " + base: study}, create...)
		if code != 0 {
			t.Fatalf("exit = %d: %s", code, out)
		}
		body := server.bodies["POST "+base]
		if body["task_type"] != "support-reply" || body["control_route"] != pilotControl || body["candidate_route"] != pilotNext ||
			body["min_completion_percent"] != 80.0 || body["min_quality_percent"] != 90.0 || body["max_p95_ms"] != 60000.0 || body["deadline_minutes"] != 10.0 {
			t.Errorf("request = %v", body)
		}
		wantOutput(t, out, "Study "+pilotStudy, "needs 80% completed, 90% quality passed", "ai studies start "+pilotStudy+" <task-id> --app shop")
	})
	t.Run("list", func(t *testing.T) {
		code, out, _ := runPilot(t, map[string]string{"GET " + base: `{"items":[` + study + `]}`}, "studies", "list", "--app", "shop")
		if code != 0 {
			t.Fatalf("exit = %d: %s", code, out)
		}
		wantOutput(t, out, pilotStudy, "support-reply", "current")
	})
	t.Run("start prints the route and trace", func(t *testing.T) {
		code, out, _ := runPilot(t, map[string]string{"PUT " + base + "/" + pilotStudy + "/tasks/" + pilotTask: `{"task_id":"` + pilotTask +
			`","trace_id":"g3_x","route_id":"` + pilotNext + `","arm":"candidate","started_at":"2026-12-20T10:00:00Z"}`},
			"studies", "start", pilotStudy, pilotTask, "--app", "shop")
		if code != 0 {
			t.Fatalf("exit = %d: %s", code, out)
		}
		wantOutput(t, out, "candidate arm, route "+pilotNext, "X-Gregale-AI-Trace: g3_x")
	})
	t.Run("outcome completed carries the quality result and a new event", func(t *testing.T) {
		key := "PUT " + base + "/" + pilotStudy + "/tasks/" + pilotTask + "/outcome"
		code, out, server := runPilot(t, map[string]string{key: ""}, "studies", "outcome", pilotStudy, pilotTask, "--app", "shop", "--status", "completed", "--quality", "passed")
		if code != 0 {
			t.Fatalf("exit = %d: %s", code, out)
		}
		body := server.bodies[key]
		if event, _ := body["event_id"].(string); body["status"] != "completed" || body["quality_passed"] != true || len(event) != 36 {
			t.Errorf("request = %v", body)
		}
		wantOutput(t, out, "Task "+pilotTask+" reported completed")
	})
	t.Run("show prints both arms and the recommendation", func(t *testing.T) {
		code, out, _ := runPilot(t, map[string]string{"GET " + base + "/" + pilotStudy: pilotReport}, "studies", "show", pilotStudy, "--app", "shop")
		if code != 0 {
			t.Fatalf("exit = %d: %s", code, out)
		}
		wantOutput(t, out, "control", "candidate", "2 (66.7%)", "100.0%", "1200 ms", "USD 0.00216", "Recommendation: keep_control (insufficient_sample)")
	})
	for name, args := range map[string][]string{
		"no app":                        {"studies", "list"},
		"unknown verb":                  {"studies", "delete", "--app", "shop"},
		"show needs a study":            {"studies", "show", "--app", "shop"},
		"start needs a task":            {"studies", "start", pilotStudy, "--app", "shop"},
		"create with the same route":    append(append([]string{}, create[:7]...), "--candidate", pilotControl, "--min-completion", "80", "--min-quality", "90", "--max-p95-ms", "60000", "--deadline-minutes", "10"),
		"completed without quality":     {"studies", "outcome", pilotStudy, pilotTask, "--app", "shop", "--status", "completed"},
		"failed with quality":           {"studies", "outcome", pilotStudy, pilotTask, "--app", "shop", "--status", "failed", "--quality", "failed"},
		"outcome with a non-UUID event": {"studies", "outcome", pilotStudy, pilotTask, "--app", "shop", "--status", "failed", "--event", "abc"},
	} {
		t.Run("refused: "+name, func(t *testing.T) {
			code, out, server := runPilot(t, nil, args...)
			if code == 0 || len(server.calls) != 0 {
				t.Fatalf("exit = %d with %d requests, want a refusal before any request: %s", code, len(server.calls), out)
			}
		})
	}
}

// ADR-20261217234800 and ADR-20261218003000: `gregale ai task-canaries`
// plans without launching, launches an explicit configuration, prints the
// review and promotes only with the reviewed revision.
func TestAITaskCanariesCLI(t *testing.T) {
	base := "/v1/apps/shop/ai-rollouts"
	canary := `{"id":"` + pilotCanary + `","config":{"task_type":"support-reply","control_route":"` + pilotControl + `","candidate_route":"` + pilotNext +
		`","prompt_version":1},"prompt":"reply","starts_at":"2026-12-20T10:00:00Z","closes_at":"2026-12-20T10:30:00Z","state":"running","reason":"","revision":7,"decided_at":null}`
	config := []string{"--app", "shop", "--task-type", "support-reply", "--control", pilotControl, "--candidate", pilotNext,
		"--min-completion", "80", "--min-quality", "90", "--max-p95-ms", "60000", "--deadline-minutes", "10",
		"--deployment", pilotDeploy, "--prompt", pilotPrompt, "--prompt-version", "1", "--enrollment-minutes", "30", "--success-rule", "reply-sent"}

	t.Run("plan sends the forecast inputs and launches nothing", func(t *testing.T) {
		args := append([]string{"task-canaries", "plan"}, config...)
		args = append(args, "--eligible-per-day", "2000", "--expected-completion", "85", "--control-cost", "0.002")
		code, out, server := runPilot(t, map[string]string{"POST " + base + "/plan": `{"status":"ready","eligible_tasks":41,"capped":false,"assignments_per_arm":2,
"completions_per_arm":1,"quality_minimum":73,"quality_minimum_one_more":110,"minimum_enrollment_minutes":900,"review_after_minutes":40,
"completion_lower_percent":null,"quality_lower_percent":null,"control_spend_millicents":400,"candidate_spend_millicents":null}`}, args...)
		if code != 0 {
			t.Fatalf("exit = %d: %s", code, out)
		}
		body := server.bodies["POST "+base+"/plan"]
		inner, _ := body["config"].(map[string]any)
		if body["eligible_per_day"] != 2000.0 || body["expected_completion_percent"] != 85.0 || body["control_millicents"] != 200.0 ||
			body["candidate_millicents"] != nil || inner["deployment_id"] != pilotDeploy || inner["prompt_id"] != pilotPrompt || inner["enrollment_minutes"] != 30.0 {
			t.Errorf("request = %v", body)
		}
		wantOutput(t, out, "Plan: ready", "41 eligible tasks", "needs 73 completed tasks", "shortest enrollment that reaches the sample: 900 minutes", "expected control spend USD 0.004")
	})
	t.Run("launch sends the configuration", func(t *testing.T) {
		code, out, server := runPilot(t, map[string]string{"POST " + base: canary}, append(append([]string{"task-canaries", "launch"}, config...), "--max-pass-loss", "2.5")...)
		if code != 0 {
			t.Fatalf("exit = %d: %s", code, out)
		}
		body := server.bodies["POST "+base]
		if body["success_rule"] != "reply-sent" || body["prompt_version"] != 1.0 || body["max_pass_loss_pp"] != 2.5 || body["control_route"] != pilotControl {
			t.Errorf("request = %v", body)
		}
		if _, sent := body["agent_receipt"]; sent {
			t.Errorf("no receipt was given, but the request carries one: %v", body)
		}
		wantOutput(t, out, "Task canary "+pilotCanary+": running, revision 7", "ai task-canaries show "+pilotCanary+" --app shop")
	})
	t.Run("launch cites the CI run that passed the approved suite", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "suite.json")
		if err := os.WriteFile(file, []byte("fixtures"), 0o600); err != nil {
			t.Fatal(err)
		}
		args := append(append([]string{"task-canaries", "launch"}, config...), "--ci-run", "123", "--ci-suite", "replies", "--ci-version", "2", "--ci-file", file)
		code, out, server := runPilot(t, map[string]string{"POST " + base: canary}, args...)
		if code != 0 {
			t.Fatalf("exit = %d: %s", code, out)
		}
		sum := sha256.Sum256([]byte("fixtures"))
		ci, _ := server.bodies["POST "+base]["ci"].(map[string]any)
		if ci["run"] != "123" || ci["suite"] != "replies" || ci["version"] != 2.0 || ci["digest"] != hex.EncodeToString(sum[:]) || ci["passed"] != true {
			t.Errorf("ci = %v", ci)
		}
	})
	t.Run("show offers the promotion the review suggests", func(t *testing.T) {
		review := `{"rollout":` + canary + `,"report":` + strings.Replace(pilotReport, `"keep_control","reasons":["insufficient_sample"]`, `"suggest_candidate","reasons":[]`, 1) +
			`,"matures_at":"2026-12-20T10:40:00Z","eligible_tasks":5,"open_calls":0,"control_fallback_percent":0,"candidate_fallback_percent":0,
"targets":[{"arm":"candidate","integration_id":"i2","model":"gpt-4o-mini","position":1,"calls":2,"failures":0,"ai_spend_millicents":144}]}`
		code, out, _ := runPilot(t, map[string]string{"GET " + base + "/" + pilotCanary: review}, "task-canaries", "show", pilotCanary, "--app", "shop")
		if code != 0 {
			t.Fatalf("exit = %d: %s", code, out)
		}
		wantOutput(t, out, "5 eligible tasks, 0 calls still open", "candidate served by i2 gpt-4o-mini (position 1): 2 calls",
			"ai task-canaries promote "+pilotCanary+" --app shop --revision 7")
		if strings.Contains(out, "lost their gateway") {
			t.Errorf("no task was lost: %s", out)
		}
		lost := strings.Replace(review, `"open_calls":0`, `"open_calls":0,"control_lost_tasks":1,"candidate_lost_tasks":2`, 1)
		_, out, _ = runPilot(t, map[string]string{"GET " + base + "/" + pilotCanary: lost}, "task-canaries", "show", pilotCanary, "--app", "shop")
		wantOutput(t, out, "1 control and 2 candidate tasks lost their gateway: left out of the comparison")
		_, out, _ = runPilot(t, map[string]string{"GET " + base + "/" + pilotCanary: strings.Replace(lost, `"suggest_candidate","reasons":[]`, `"keep_control","reasons":["incomplete_spend"]`, 1)},
			"task-canaries", "show", pilotCanary, "--app", "shop")
		wantOutput(t, out, "tasks lost their gateway: their spend is unknown")
	})
	t.Run("promote sends the reviewed revision", func(t *testing.T) {
		key := "POST " + base + "/" + pilotCanary + "/decision"
		code, out, server := runPilot(t, map[string]string{key: strings.Replace(canary, `"running","reason":""`, `"promoted","reason":"operator_approval"`, 1)},
			"task-canaries", "promote", pilotCanary, "--app", "shop", "--revision", "7")
		if code != 0 {
			t.Fatalf("exit = %d: %s", code, out)
		}
		if body := server.bodies[key]; body["action"] != "promote" || body["revision"] != 7.0 {
			t.Errorf("request = %v", body)
		}
		wantOutput(t, out, "promoted (operator_approval)")
	})
	t.Run("stop", func(t *testing.T) {
		key := "POST " + base + "/" + pilotCanary + "/decision"
		code, out, server := runPilot(t, map[string]string{key: strings.Replace(canary, `"running","reason":""`, `"stopped","reason":"operator_stop"`, 1)},
			"task-canaries", "stop", pilotCanary, "--app", "shop")
		if code != 0 || server.bodies[key]["action"] != "stop" {
			t.Fatalf("exit = %d, request = %v: %s", code, server.bodies[key], out)
		}
		wantOutput(t, out, "stopped (operator_stop)")
	})
	for name, args := range map[string][]string{
		"promote without a revision":  {"task-canaries", "promote", pilotCanary, "--app", "shop"},
		"launch without a deployment": append([]string{"task-canaries", "launch"}, config[:16]...),
		"CI evidence without a run":   append(append([]string{"task-canaries", "launch"}, config...), "--ci-suite", "replies", "--ci-version", "2", "--ci-digest", strings.Repeat("a", 64)),
		"CI evidence without a file":  append(append([]string{"task-canaries", "launch"}, config...), "--ci-run", "123", "--ci-suite", "replies", "--ci-version", "2"),
		"plan without volume":         append([]string{"task-canaries", "plan"}, config...),
		"plan with a comparison":      append(append([]string{"task-canaries", "plan"}, config...), "--eligible-per-day", "10", "--expected-completion", "80", "--comparison", pilotStudy),
		"stop needs a canary":         {"task-canaries", "stop", "--app", "shop"},
	} {
		t.Run("refused: "+name, func(t *testing.T) {
			code, out, server := runPilot(t, nil, args...)
			if code == 0 || len(server.calls) != 0 {
				t.Fatalf("exit = %d with %d requests, want a refusal before any request: %s", code, len(server.calls), out)
			}
		})
	}
}

// ADR-20261217191000: `gregale ai dev` issues a scoped credential and shows
// its secret once, keeps it out of the output with --token-out, and pins and
// checks a fixture suite by the file's SHA-256.
func TestAIDevCLI(t *testing.T) {
	base := "/v1/apps/shop/ai-development"
	const secret = "gai_dev_secret_value"
	issued := `{"access_token":{"id":"` + pilotToken + `","app_id":"a","name":"laptop","integration_id":"` + pilotControl +
		`","environment":"development","models":["gpt-4o-mini"],"budget_millicents":50000,"pilot":false,"expires_at":"2026-12-20T11:00:00Z","used_millicents":0,"calls":0},"token":"` + secret + `"}`
	issue := []string{"dev", "issue", "--app", "shop", "--name", "laptop", "--integration", pilotControl, "--model", "gpt-4o-mini", "--budget", "0.5"}

	t.Run("issue prints the credential once", func(t *testing.T) {
		code, out, server := runPilot(t, map[string]string{"POST " + base + "/tokens": issued}, issue...)
		if code != 0 {
			t.Fatalf("exit = %d: %s", code, out)
		}
		body := server.bodies["POST "+base+"/tokens"]
		if body["name"] != "laptop" || body["environment"] != "development" || body["budget_millicents"] != 50000.0 || body["expires_in_hours"] != 1.0 ||
			len(body["models"].([]any)) != 1 || body["approve_preview"] != nil {
			t.Errorf("request = %v", body)
		}
		wantOutput(t, out, "Development credential laptop ("+pilotToken+")", "budget USD 0.5", secret)
	})
	t.Run("token-out keeps the credential out of the output", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "token")
		code, out, _ := runPilot(t, map[string]string{"POST " + base + "/tokens": issued}, append(append([]string{}, issue...), "--token-out", path)...)
		if code != 0 || strings.Contains(out, secret) {
			t.Fatalf("exit = %d, output must not carry the credential: %s", code, out)
		}
		stored, err := os.ReadFile(path)
		info, statErr := os.Stat(path)
		if err != nil || statErr != nil || strings.TrimSpace(string(stored)) != secret || info.Mode().Perm() != 0o600 {
			t.Fatalf("stored %q, mode %v, errors %v %v", stored, info, err, statErr)
		}
	})
	t.Run("an existing token-out file revokes the credential", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "token")
		if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		code, out, server := runPilot(t, map[string]string{"POST " + base + "/tokens": issued, "DELETE " + base + "/tokens/" + pilotToken: ""},
			append(append([]string{}, issue...), "--token-out", path)...)
		if kept, _ := os.ReadFile(path); code == 0 || string(kept) != "keep" || len(server.calls) != 2 || strings.Contains(out, secret) {
			t.Fatalf("exit = %d, file %q, requests %v: %s", code, kept, server.calls, out)
		}
	})
	t.Run("a failed revoke names the credential to revoke", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "token")
		if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		stderr, restore := main.CaptureStderr(t)
		code, out, _ := runPilot(t, map[string]string{"POST " + base + "/tokens": issued, "DELETE " + base + "/tokens/" + pilotToken: pilotUnavailable},
			append(append([]string{}, issue...), "--token-out", path)...)
		restore()
		if code == 0 || strings.Contains(out+stderr.String(), secret) {
			t.Fatalf("exit = %d: %s%s", code, out, stderr.String())
		}
		wantOutput(t, stderr.String(), "revoking it failed", "gregale ai dev revoke "+pilotToken+" --app shop")
		if strings.Contains(stderr.String(), "it was revoked") {
			t.Errorf("claims the credential was revoked: %s", stderr.String())
		}
	})
	t.Run("status and revoke", func(t *testing.T) {
		code, out, _ := runPilot(t, map[string]string{"GET " + base: `{"tokens":[` + strings.TrimSuffix(strings.TrimPrefix(strings.Split(issued, `,"token"`)[0], `{"access_token":`), "") +
			`],"calls":[],"pilot":false,"pilot_calls":0,"pilot_cost_millicents":0,"upgraded_after_pilot":false}`}, "dev", "status", "--app", "shop")
		if code != 0 {
			t.Fatalf("exit = %d: %s", code, out)
		}
		wantOutput(t, out, pilotToken, "laptop", "development", "gpt-4o-mini")
		code, out, _ = runPilot(t, map[string]string{"DELETE " + base + "/tokens/" + pilotToken: ""}, "dev", "revoke", pilotToken, "--app", "shop")
		if code != 0 {
			t.Fatalf("revoke exit = %d: %s", code, out)
		}
		wantOutput(t, out, "revoked")
	})
	t.Run("approve and check send the file's SHA-256", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "fixtures.jsonl")
		if err := os.WriteFile(file, []byte("reviewed fixtures"), 0o600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte("reviewed fixtures"))
		digest := hex.EncodeToString(sum[:])
		answer := `{"name":"smoke","version":1,"digest":"` + digest + `"}`
		for verb, key := range map[string]string{"approve": "PUT " + base + "/suites", "check": "POST " + base + "/checks"} {
			code, out, server := runPilot(t, map[string]string{key: answer}, "dev", verb, "--app", "shop", "--suite", "smoke", "--version", "1", "--file", file)
			if body := server.bodies[key]; code != 0 || body["digest"] != digest || body["name"] != "smoke" || body["version"] != 1.0 {
				t.Fatalf("%s: exit = %d, request = %v: %s", verb, code, body, out)
			}
			wantOutput(t, out, "Suite smoke version 1", digest)
		}
	})
	for name, args := range map[string][]string{
		"issue without a budget":      issue[:len(issue)-2],
		"issue without a model":       {"dev", "issue", "--app", "shop", "--name", "laptop", "--integration", pilotControl, "--budget", "0.5"},
		"issue over the budget limit": append(append([]string{}, issue[:len(issue)-1]...), "10.01"),
		"preview without approval":    append(append([]string{}, issue...), "--environment", "preview"),
		"suite with file and digest":  {"dev", "check", "--app", "shop", "--suite", "smoke", "--version", "1", "--file", "x", "--digest", strings.Repeat("a", 64)},
		"suite without a version":     {"dev", "approve", "--app", "shop", "--suite", "smoke", "--digest", strings.Repeat("a", 64)},
		"revoke needs a credential":   {"dev", "revoke", "--app", "shop"},
	} {
		t.Run("refused: "+name, func(t *testing.T) {
			code, out, server := runPilot(t, nil, args...)
			if code == 0 || len(server.calls) != 0 {
				t.Fatalf("exit = %d with %d requests, want a refusal before any request: %s", code, len(server.calls), out)
			}
		})
	}
}
