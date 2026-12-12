package journeys

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// customerOperationsSDK is the published Node SDK the Operations starters
// install instead of their bundled tarball.
const customerOperationsSDK = "^0.1.0"

// customerOperationHold is the export size the journey's patched handlers
// treat as "hold until stopped", so cancellation and the deadline cut always
// meet a running attempt. Every starter accepts it (the workflow caps at 100).
const customerOperationHold = 99

// customerOperationKind is one execution kind of the Operations beta.
type customerOperationKind struct {
	name, template string
	job            bool
}

// TestCustomerOperations is the Operations beta journey (ADR-20261017102231
// amendment 1, Stage B). For each execution kind it deploys the starter and,
// as a platform tenant, runs one Operation through submission, progress, a
// typed result and its completion webhook; cancels a second one while it runs;
// and lets a third hit its deadline, so the owner records a recovery decision.
// The workflow kind also waits for, and receives, a signal. Admission needs
// the operations flag for the journey account and the operator's
// operations_general_admission switch; the journey skips while the flag is
// off, unless GREGALE_JOURNEY_REQUIRE_OPERATIONS=1 makes that a failure.
func TestCustomerOperations(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	if os.Getenv("GREGALE_JOURNEY_REQUIRE_OPERATIONS") != "1" {
		requireCapabilities(t, tg, "operations")
	}
	for _, kind := range []customerOperationKind{
		{name: "http", template: "customer-operation-export"},
		{name: "workflow", template: "customer-operation-workflow-export"},
		{name: "job", template: "customer-operation-job-export", job: true},
	} {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			testCustomerOperationKind(t, tg, kind)
		})
	}
}

// customerOperationRun is the state one kind's story shares across steps.
type customerOperationRun struct {
	tg                        *target
	kind                      customerOperationKind
	slug, jobName, boundedJob string
	webhookID                 string
	definitionID, boundedID   string
	tenantToken               string
}

func testCustomerOperationKind(t *testing.T, tg *target, kind customerOperationKind) {
	r := &customerOperationRun{tg: tg, kind: kind, slug: tg.app(t, "ops-"+kind.name)}
	s := newStory(t)

	s.step("reserve_app", func(t *testing.T) {
		tg.ok(t, 2*time.Minute, "deploy", "--name", r.slug, "--create-only", "--yes", "--no-require-authn")
		tg.ok(t, 5*time.Minute, "env", "set", "--app", r.slug, "GREGALE_API_URL="+tg.api, "GREGALE_EXPORT_SCOPE=default", "HOST=0.0.0.0")
	})
	s.step("completion_webhook", func(t *testing.T) {
		doc := object(t, tg.ok(t, time.Minute, "webhook", "create", "--app", r.slug,
			"--target-url", tg.appURL(r.slug)+customerOperationHookPath, "--event", "operation.finished").stdout)
		if r.webhookID = str(doc, "id"); r.webhookID == "" {
			t.Fatalf("webhook create printed no id: %s", compact(doc))
		}
		if secret := str(doc, "webhook_secret"); secret != "" {
			tg.addSensitive(secret)
		}
	})
	if kind.job {
		s.step("create_job", func(st *testing.T) { r.createJob(st, t) })
	}
	s.step("deploy_starter", r.deployStarter)
	s.step("tenant_credential", r.mintTenantToken)

	var succeeded string
	s.step("submit_to_result", func(t *testing.T) { succeeded = r.submitToResult(t) })
	s.check("completion_delivered", func(t *testing.T) { r.waitDelivered(t, succeeded) })
	s.check("owner_sees_success", func(t *testing.T) {
		res := tg.ok(t, time.Minute, "customer-operations", "get", succeeded, "--app", r.slug)
		if doc := object(t, res.stdout); str(doc, "state") != "succeeded" {
			t.Fatalf("owner view = %s; want succeeded", compact(doc))
		}
	})
	s.check("cancel_running", r.cancelRunning)
	s.check("deadline_recovery_decision", r.deadlineRecovery)
}

// customerOperationHookPath receives the completion webhook on the starter.
const customerOperationHookPath = "/journey/completion"

// customerOperationJobSource is the journey's Job: the starter's export over
// the published SDK runtime, with the hold the other kinds get by patching.
const customerOperationJobSource = `import {runJobOperation} from '@gregale/sdk-node/preview/job-operations-runtime';
const hold = signal => new Promise((resolve, reject) => {
  const timer = setTimeout(resolve, 600000);
  signal.addEventListener('abort', () => { clearTimeout(timer); reject(signal.reason); }, {once: true});
});
await runJobOperation({apiURL: process.env.GREGALE_API_URL, env: process.env, fetch}, async (input, scope) => {
  await scope.progress({report_id: 'generating', stage: 'generating', completed: 0, total: input.count});
  if (input.count === 99) await hold(scope.signal);
  let csv = 'id,value\n';
  for (let i = 1; i <= input.count; i++) csv += i + ',' + (i * 10) + '\n';
  await scope.checkpoint();
  const artifact = await scope.uploadArtifact({report_id: 'export-csv', name: 'export.csv', data: csv, maxBytes: 32768});
  scope.throwIfStopped();
  return {rows: input.count, artifact_id: artifact.id};
});
`

// customerOperationJobCommand installs the published SDK into the public
// Node image and runs the Job source from the environment, so the journey
// needs no image pipeline.
const customerOperationJobCommand = `set -e
mkdir -p /tmp/job && cd /tmp/job
printf '{"type":"module","private":true}' > package.json
npm install --silent --no-audit --no-fund --ignore-scripts @gregale/sdk-node@0.1.0
printf '%s' "$JOURNEY_JOB_SOURCE" > job.mjs
exec node job.mjs`

// customerOperationBoundedJobTimeout is the bounded Job's run timeout, its
// definition's deadline (job operations take their deadline from the run, not
// from limits). The run also installs the SDK, so it leaves that install
// minutes of room: the cut must land on a claimed, held attempt.
const customerOperationBoundedJobTimeout = 240 * time.Second

// createJob registers the journey's two Jobs: the export and the bounded
// copy. Their deletion is registered on the kind's test, not this step's, so
// they live until every later step has run.
func (r *customerOperationRun) createJob(t, kind *testing.T) {
	tg := r.tg
	r.jobName, r.boundedJob = tg.slug("ops-job"), tg.slug("ops-job-b")
	bounded := strconv.Itoa(int(customerOperationBoundedJobTimeout / time.Second))
	for _, job := range []struct{ name, timeout string }{{r.jobName, "300"}, {r.boundedJob, bounded}} {
		kind.Cleanup(func() {
			if tg.keep && kind.Failed() {
				return
			}
			if res := tg.run(kind, time.Minute, "job", "delete", job.name); res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
				kind.Logf("warning: cleanup could not delete job %s (%s)", job.name, res.problem())
			}
		})
		tg.ok(t, 2*time.Minute, "job", "create", job.name, "--image", "node:22-bookworm-slim",
			"--ram", "512", "--timeout", job.timeout, "--parallelism", "1",
			"--env", "GREGALE_API_URL="+tg.api, "--env", "HOME=/tmp/job", "--env", "JOURNEY_JOB_SOURCE="+customerOperationJobSource,
			"--", "/bin/sh", "-c", customerOperationJobCommand)
	}
	for _, name := range []string{r.jobName, r.boundedJob} {
		tg.ok(t, 6*time.Minute, "job", "get", name, "--wait-ready", "--timeout", "5m")
	}
}

func (r *customerOperationRun) deployStarter(t *testing.T) {
	tg := r.tg
	dir := filepath.Join(t.TempDir(), "src")
	tg.ok(t, 2*time.Minute, "init", "--template", r.kind.template, "--path", dir)
	useRegistrySDK(t, dir)
	patchCustomerOperationStarter(t, dir, r.kind, r.webhookID, r.jobName, r.boundedJob)
	receipt := tg.deployWith(t, r.slug, false, "--path", dir, "--platform-tenant-required")
	deployment := str(receipt, "id")
	for name, dst := range map[string]*string{"customer-export": &r.definitionID, "customer-export-bounded": &r.boundedID} {
		res := tg.ok(t, time.Minute, "customer-operations", "definitions", "get", name, "--app", r.slug, "--deployment", deployment)
		if *dst = str(object(t, res.stdout), "id"); *dst == "" {
			t.Fatalf("definition get %s printed no id: %s", name, tail(string(res.stdout), 500))
		}
	}
}

func (r *customerOperationRun) mintTenantToken(t *testing.T) {
	tg := r.tg
	ref := tg.slug("ops-" + r.kind.name)
	tenant := object(t, tg.ok(t, time.Minute, "api", "tenant", "create", "--external-ref", ref, "--name", "Operations journey "+r.kind.name).stdout)
	tenantID := str(tenant, "id")
	if tenantID == "" {
		t.Fatalf("tenant create printed no id: %s", compact(tenant))
	}
	res := tg.apiCall(http.MethodPost, "/v1/account/platform-tenants/"+tenantID+"/access-tokens", map[string]any{
		"name":   "operations-journey",
		"scopes": []string{"platform_tenant:operations:read", "platform_tenant:operations:manage"},
	}, tg.token)
	if res.status != http.StatusCreated {
		t.Fatalf("mint tenant token: %s", res)
	}
	if r.tenantToken = str(jsonBody(t, res), "token"); r.tenantToken == "" {
		t.Fatal("tenant token response carried no token")
	}
	tg.addSensitive(r.tenantToken)
}

// submitToResult starts an Operation as the tenant (start signals the
// workflow's payment wait) and returns the ID once it succeeded with progress
// and a typed result.
func (r *customerOperationRun) submitToResult(t *testing.T) string {
	start := time.Now()
	id := r.start(t, r.definitionID, 3, "result")
	op := r.waitFor(t, id, "succeeded", 6*time.Minute, func(op map[string]any) bool {
		failIfSettledOtherwise(t, op, "succeeded")
		return str(op, "state") == "succeeded"
	})
	t.Logf("metric operations_%s_start_to_success_s=%.1f", r.kind.name, time.Since(start).Seconds())
	if field(op, "result") == nil || str(op, "result.artifact_id") == "" {
		t.Fatalf("succeeded without a typed result: %s", compact(op))
	}
	if field(op, "progress") == nil {
		t.Fatalf("succeeded without reported progress: %s", compact(op))
	}
	return id
}

func (r *customerOperationRun) waitDelivered(t *testing.T, id string) {
	r.waitFor(t, id, "completion webhook delivered", 5*time.Minute, func(op map[string]any) bool {
		switch state := str(op, "completion_delivery.state"); state {
		case "dead", "configuration_failed", "delivery_expired", "not_requested":
			t.Fatalf("completion delivery %s: %s", state, compact(field(op, "completion_delivery")))
		}
		return str(op, "completion_delivery.state") == "succeeded"
	})
}

// cancelRunning cancels a held Operation once its attempt reported progress.
// The handler stops cooperatively; whether the platform settles it cancelled
// or asks for reconciliation, it never publishes a result, and a
// reconciliation is resolved as cancelled.
func (r *customerOperationRun) cancelRunning(t *testing.T) {
	id := r.start(t, r.definitionID, customerOperationHold, "cancel")
	op := r.waitFor(t, id, "running with progress", 5*time.Minute, func(op map[string]any) bool {
		failIfSettledOtherwise(t, op, "running")
		return str(op, "state") == "running" && field(op, "progress") != nil
	})
	res := r.tenant(http.MethodPost, "/"+id+"/cancel", map[string]any{"expected_generation": generation(t, op)})
	if res.status/100 != 2 {
		t.Fatalf("cancel: %s", res)
	}
	op = r.waitFor(t, id, "settled after cancellation", 5*time.Minute, func(op map[string]any) bool {
		state := str(op, "state")
		if state == "succeeded" || state == "failed" {
			t.Fatalf("cancelled operation settled %s: %s", state, compact(op))
		}
		return state == "cancelled" || state == "requires_reconciliation"
	})
	if field(op, "result") != nil {
		t.Fatalf("cancelled operation published a result: %s", compact(op))
	}
	if str(op, "state") == "requires_reconciliation" {
		r.recover(t, id, generation(t, op), "cancelled", "cancel")
	}
}

// deadlineRecovery holds an Operation past its deadline (60 s; for the job
// kind, the bounded Job's run timeout). The cut attempt
// may have had an effect, so the platform asks for reconciliation and the
// owner records the decision.
func (r *customerOperationRun) deadlineRecovery(t *testing.T) {
	id := r.start(t, r.boundedID, customerOperationHold, "deadline")
	op := r.waitFor(t, id, "requires reconciliation after the deadline", customerOperationBoundedJobTimeout+5*time.Minute, func(op map[string]any) bool {
		if state := str(op, "state"); state == "succeeded" || state == "failed" || state == "cancelled" {
			t.Fatalf("deadline cut settled %s (%s) without a recovery decision: %s", state, str(op, "failure_code"), compact(op))
		}
		return str(op, "state") == "requires_reconciliation"
	})
	r.recover(t, id, generation(t, op), "failed", "deadline")
}

func (r *customerOperationRun) recover(t *testing.T, id string, gen int, resolution, label string) {
	dir := t.TempDir()
	writeFile(t, dir, "evidence.txt", "Operations journey "+r.tg.runID+": the held export wrote nothing outside Gregale.\n")
	r.tg.ok(t, time.Minute, "customer-operations", "recover", id, "--app", r.slug,
		"--expected-generation", strconv.Itoa(gen), "--recovery-id", "journey-"+r.tg.runID+"-"+r.kind.name+"-"+label,
		"--resolution", resolution, "--evidence-file", filepath.Join(dir, "evidence.txt"))
	r.waitFor(t, id, resolution+" after the recovery decision", 3*time.Minute, func(op map[string]any) bool {
		return str(op, "state") == resolution
	})
}

// start submits an export as the tenant and returns the Operation ID.
func (r *customerOperationRun) start(t *testing.T, definitionID string, count int, label string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"definition_id": definitionID, "input": map[string]any{"count": count}})
	res := send(http.MethodPost, r.tg.api+"/v1/platform-tenant-self/customer-operations", map[string]string{
		"Authorization":   "Bearer " + r.tenantToken,
		"Content-Type":    "application/json",
		"Idempotency-Key": "journey-" + r.tg.runID + "-" + r.kind.name + "-" + label,
	}, body)
	if res.status == http.StatusServiceUnavailable {
		t.Fatalf("Operations admission is closed for this account: turn on operations_general_admission and the operations flag (ADR-20261017102231 amendment 2): %s", res)
	}
	if res.status != http.StatusAccepted {
		t.Fatalf("start %s: %s", label, res)
	}
	id := str(jsonBody(t, res), "id")
	if id == "" {
		t.Fatalf("start %s accepted without an id: %s", label, res)
	}
	if r.kind.name == "workflow" {
		r.signalPayment(t, id, label)
	}
	return id
}

// signalPayment waits for the workflow's payment wait and resumes it with the
// tenant's signal.
func (r *customerOperationRun) signalPayment(t *testing.T, id, label string) {
	t.Helper()
	r.waitFor(t, id, "waiting on the payment event", 3*time.Minute, func(op map[string]any) bool {
		failIfSettledOtherwise(t, op, "waiting")
		return str(op, "state") == "waiting" && str(op, "waiting.kind") == "event" && str(op, "waiting.step") == "payment"
	})
	res := r.tenant(http.MethodPost, "/"+id+"/signals", map[string]any{
		"signal_id": "journey-" + r.tg.runID + "-" + label, "event": "payment.succeeded", "payload": map[string]any{"charge": "journey"},
	})
	if res.status/100 != 2 {
		t.Fatalf("signal the payment wait of %s: %s", label, res)
	}
}

// tenant calls the tenant's own Operation routes.
func (r *customerOperationRun) tenant(method, suffix string, payload any) httpResult {
	var body []byte
	if payload != nil {
		body, _ = json.Marshal(payload)
	}
	return send(method, r.tg.api+"/v1/platform-tenant-self/customer-operations"+suffix, map[string]string{
		"Authorization": "Bearer " + r.tenantToken,
		"Content-Type":  "application/json",
	}, body)
}

// waitFor polls the tenant's view of an Operation until done reports true.
func (r *customerOperationRun) waitFor(t *testing.T, id, what string, timeout time.Duration, done func(map[string]any) bool) map[string]any {
	t.Helper()
	var last map[string]any
	eventually(t, "operation "+id+" "+what, timeout, 3*time.Second, func() (bool, string) {
		res := fetch(http.MethodGet, r.tg.api+"/v1/platform-tenant-self/customer-operations/"+id,
			map[string]string{"Authorization": "Bearer " + r.tenantToken})
		if res.status != http.StatusOK {
			return false, res.String()
		}
		last = jsonBody(t, res)
		return done(last), "state " + str(last, "state")
	})
	return last
}

// failIfSettledOtherwise stops a wait that can no longer reach want.
func failIfSettledOtherwise(t *testing.T, op map[string]any, want string) {
	t.Helper()
	switch state := str(op, "state"); state {
	case "succeeded", "failed", "cancelled", "requires_reconciliation":
		if state != want {
			t.Fatalf("operation settled %s (%s) while waiting for %s: %s", state, str(op, "failure_code"), want, compact(op))
		}
	}
}

func generation(t *testing.T, op map[string]any) int {
	t.Helper()
	gen, err := strconv.Atoi(str(op, "generation"))
	if err != nil || gen < 1 {
		t.Fatalf("operation has no generation: %s", compact(op))
	}
	return gen
}

// useRegistrySDK points a starter at the published SDK instead of the tarball
// its README asks developers to build.
func useRegistrySDK(t *testing.T, dir string) {
	t.Helper()
	replaceInStarter(t, dir, "package.json", `"file:packages/gregale-sdk.tgz"`, `"`+customerOperationsSDK+`"`)
}

// patchCustomerOperationStarter adds what the journey needs and a developer
// does not: a route that accepts the completion webhook, a held export for
// cancellation and the deadline, a bounded copy of the definition, the
// workflow's payment wait, and the journey's own Job.
func patchCustomerOperationStarter(t *testing.T, dir string, kind customerOperationKind, webhookID, jobName, boundedJob string) {
	t.Helper()
	const notFound = `res.statusCode = 404; res.end('Not found');`
	replaceInStarter(t, dir, "server.mjs", notFound,
		`if (req.method === 'POST' && path === '`+customerOperationHookPath+`') { for await (const _ of req) {} res.statusCode = 204; res.end(); return; }
      `+notFound)
	const hold = `await new Promise((resolve, reject) => { const timer = setTimeout(resolve, 600000); scope.signal.addEventListener('abort', () => { clearTimeout(timer); reject(scope.signal.reason); }, {once: true}); });`
	switch kind.name {
	case "http":
		const progress = `await runtime.progress({report_id: 'generating', stage: 'generating', completed: 0, total: input.count});`
		replaceInStarter(t, dir, "export.mjs", progress, progress+"\n    if (input.count === 99) "+hold)
		replaceInStarter(t, dir, "server.mjs", `req.method === 'POST' && path === '/exports'`,
			`req.method === 'POST' && (path === '/exports' || path === '/exports/bounded')`)
	case "workflow":
		replaceInStarter(t, dir, "server.mjs", `const result = exportStep(path, await readInput(req, scope));`,
			`const input = await readInput(req, scope);
    if (path === '/collect' && input?.count === 99) `+hold+`
    const result = exportStep(path, input);`)
		// An operation workflow is one linear chain and a step reads only its
		// direct dependency, so the wait leads; collect then receives the
		// Operation's input, as it does as the first step.
		replaceInStarter(t, dir, "gregale.yaml", `    steps:
      - name: collect
        path: /collect
`, `    steps:
      - name: payment
        wait_for_event: payment.succeeded
        timeout: 10m
      - name: collect
        path: /collect
        depends_on: [payment]
`)
		replaceInStarter(t, dir, "gregale.yaml", `progress_stages: [collect, transform, finish]`, `progress_stages: [payment, collect, transform, finish]`)
	case "job":
		replaceInStarter(t, dir, "gregale.yaml", `job: customer-export-job`, `job: `+jobName)
	}
	addBoundedOperation(t, dir, webhookID, boundedJob)
}

// addBoundedOperation declares the completion webhook on the starter's
// operation and appends a copy, customer-export-bounded, with a 60 s deadline:
// limits for HTTP and workflow, the bounded Job's run timeout for a job.
func addBoundedOperation(t *testing.T, dir, webhookID, boundedJob string) {
	t.Helper()
	path := filepath.Join(dir, "gregale.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	manifest := string(raw)
	const recovery = "    recovery: reconcile_on_unknown\n"
	start := strings.Index(manifest, "operations:\n  - name: customer-export\n")
	if start < 0 || strings.Count(manifest, recovery) != 1 || !strings.HasSuffix(manifest, recovery) {
		t.Fatalf("starter manifest changed shape; update the journey: %s", manifest)
	}
	manifest = strings.Replace(manifest, recovery, recovery+"    completion_webhook_id: "+webhookID+"\n", 1)
	operation := manifest[start+len("operations:\n"):]
	bounded := strings.Replace(operation, "  - name: customer-export\n", "  - name: customer-export-bounded\n", 1)
	bounded = strings.Replace(bounded, "    path: /exports\n", "    path: /exports/bounded\n", 1)
	if boundedJob == "" {
		bounded += "    limits:\n      deadline_seconds: 60\n"
	} else if bounded = regexp.MustCompile(`(?m)^    job: .*$`).ReplaceAllString(bounded, "    job: "+boundedJob); !strings.Contains(bounded, boundedJob) {
		t.Fatalf("job starter manifest has no job line: %s", bounded)
	}
	manifest += bounded
	if err := os.WriteFile(path, []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
}

// replaceInStarter replaces the one occurrence of old in a starter file and
// fails when the starter no longer has it.
func replaceInStarter(t *testing.T, dir, name, old, replacement string) {
	t.Helper()
	path := filepath.Join(dir, name)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(raw), old) != 1 {
		t.Fatalf("starter %s no longer has %q exactly once; update the journey", name, old)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(raw), old, replacement, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}
