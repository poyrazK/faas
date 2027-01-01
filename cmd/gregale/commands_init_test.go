// commands_init_test.go — Wave 0 PR-B customer-facing scaffolder tests.
//
// Mirrors the `gregale sign-keys` test style (sign_keys_test.go): the
// surface is purely local (no httptest, no authedClient, no SDK
// round-trip), so the only I/O the tests exercise is the disk under
// t.TempDir() and the osStdout / os.Stderr package seams. The
// `swapIO` and `swapStdout` helpers from sign_keys_test.go are reused.
//
// What we cover:
//   - every Wave 0 PR-B template plus the event-worker and queue-worker starters materialize with the expected
//     file set and a README that mentions the right `gregale secrets
//     set` commands (drift pin between the CLI hint and the README)
//   - missing / unknown / non-empty --path rejection paths
//   - the --deploy chain passes --template + --name through to
//     cmdDeployTarball (verified indirectly via the cmdDeployTarball
//     failure path — we stub the authedClient by not setting FAAS_TOKEN,
//     so the chain returns 1 with the expected "Not logged in" error)
//   - cwd is NOT mutated by the chain (the plan-agent risk #1)
//   - help output carries the docs URL
package main_test

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/cmd/gregale/templates"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

// TestCmdInit_AllTemplatesMaterialize: every Wave 0 PR-B template
// (s3-uploader, slack-bot, rest-api-postgres, cron-worker) plus the
// event-worker and queue-worker starters write the
// expected file set to a fresh t.TempDir() via runCmdInit. Pinned so a
// future template addition can't silently drop the README or
// package.json. The pre-existing seven templates are out of scope for
// this PR — they were tested by their own embed_test.go round-trip.
func TestCmdInit_AllTemplatesMaterialize(t *testing.T) {
	cases := []struct {
		name      string
		files     []string // files that must exist post-materialize
		readmeHas []string // substrings the README must contain
	}{
		{
			name:      "object-storage-python",
			files:     []string{"handler.py", "app.py", "storage.py", "gregale.yaml", "Dockerfile", "requirements.txt", "runtime/__init__.py", "runtime/_async_binding_client_runtime.py", "runtime/async_object_storage_runtime.py", "runtime/async_secret_reload_runtime.py", "README.md"},
			readmeHas: []string{"GREGALE_S3_ASSETS", "STORAGE_APP_TOKEN", "gregale add bucket", "--create-only", "SIGHUP", "lease", "after_restore"},
		},
		{
			name:      "object-storage-node",
			files:     []string{"app.mjs", "server.mjs", "gregale.yaml", "runtime/object-storage-runtime.js", "runtime/secret-reload-runtime.js", "package.json", "package-lock.json", "Dockerfile", "README.md"},
			readmeHas: []string{"GREGALE_S3_ASSETS", "gregale add bucket", "STORAGE_APP_TOKEN", "SIGHUP", "lease", "--create-only", "after_restore"},
		},
		{
			name:      "web-watch",
			files:     []string{"server.js", "tools.js", "watches.js", "compare.js", "fetch.js", "database.js", "schema.sql", "migrate.js", "gregale.yaml", "Procfile", "package.json", "package-lock.json", "README.md", "test/web-watch.test.js", ".gregaleignore"},
			readmeHas: []string{"WATCH_TOKEN", "gregale_watch_url", "gregale_watch_search", "gregale cron create", "MIGRATION_DATABASE_URL"},
		},
		{
			name:      "customer-platform",
			files:     []string{"app/server.js", "app/http.js", "app/store.js", "app/schema.sql", "app/migrate.js", "tools/customer.js", "tools/client.js", "Procfile", "Dockerfile", "package.json", "package-lock.json", "README.md"},
			readmeHas: []string{"platform_tenant_required", "DATABASE_URL", "BYPASSRLS", "gregale env set", "retry", "suspend"},
		},
		{
			name:  "s3-uploader",
			files: []string{"handler.js", "package.json", "README.md"},
			readmeHas: []string{
				"S3_BUCKET",
				"gregale env set",
				"--create-only",
				"AWS S3", // mentions S3-compatible provider
			},
		},
		{
			name:  "slack-bot",
			files: []string{"handler.js", "package.json", "README.md"},
			readmeHas: []string{
				"SLACK_SIGNING_SECRET",
				"gregale env set",
				"--create-only",
				"HMAC-SHA256",
			},
		},
		{
			name:  "rest-api-postgres",
			files: []string{"handler.js", "database.js", "runtime/postgres-pool-runtime.js", "runtime/binding-client-runtime.js", "runtime/secret-reload-runtime.js", "Dockerfile", "migrate.js", "schema.sql", "Procfile", "package.json", "README.md"},
			readmeHas: []string{
				"MIGRATION_DATABASE_URL",
				"DATABASE_URL",
				"gregale env set",
				"--create-only",
				"Neon",
			},
		},
		{
			name:      "rest-api-postgres-python",
			files:     []string{"handler.py", "app.py", "database.py", "migrate.py", "schema.sql", "Procfile", "gregale.yaml", "Dockerfile", "requirements.txt", "runtime/__init__.py", "runtime/_binding_client_runtime.py", "runtime/async_postgres_pool_runtime.py", "runtime/async_secret_reload_runtime.py", "README.md"},
			readmeHas: []string{"DATABASE_URL", "MIGRATION_DATABASE_URL", "--create-only", "Neon", "after_restore", "gregale env set"},
		},
		{
			name:  "secret-reload-node",
			files: []string{"handler.js", "database.js", "runtime/postgres-pool-runtime.js", "runtime/binding-client-runtime.js", "runtime/secret-reload-runtime.js", "secret-reload.test.js", "package.json", "package-lock.json", "Dockerfile", "README.md"},
			readmeHas: []string{
				"SIGHUP",
				"DATABASE_URL",
				"gregale env rotate",
				"--wait-for-ack",
			},
		},
		{
			name:  "cron-worker",
			files: []string{"handler.js", "package.json", "README.md"},
			readmeHas: []string{
				"QSTASH_CURRENT_SIGNING_KEY",
				"QSTASH_NEXT_SIGNING_KEY",
				"UPSTASH_REDIS_REST_URL",
				"gregale env set",
				"--create-only",
			},
		},
		{
			name:  "webhook-receiver",
			files: []string{"handler.js", "package.json", "README.md"},
			readmeHas: []string{
				"WEBHOOK_SECRET",
				"X-Webhook-Secret",
				"gregale env set",
			},
		},
		{
			name:  "ai-chat",
			files: []string{"handler.js", "package.json", "README.md"},
			readmeHas: []string{
				"OPENAI_API_KEY",
				"ANTHROPIC_API_KEY",
				"gregale env set",
				"--create-only",
			},
		},
		{
			name:  "event-worker",
			files: []string{"handler.js", "package.json", "gregale.yaml", "README.md"},
			readmeHas: []string{
				"event_triggers",
				"gregale event publish",
				"invoice.paid",
			},
		},
		{
			name:  "queue-worker",
			files: []string{"handler.js", "package.json", "gregale.yaml", "README.md"},
			readmeHas: []string{
				"queue binding",
				"queue-depth autoscaling",
				"gregale queue send",
				"gregale queue dlq",
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), c.name)
			stdout, _, restore := main.SwapIO(t)
			defer restore()
			code := main.RunCmdInit(c.name, dest, false, "", (*main.OsStdout), os.Stderr)
			if code != 0 {
				t.Fatalf("runCmdInit(%q, ...) = %d, want 0; stdout=%q", c.name, code, stdout.String())
			}
			for _, f := range c.files {
				if _, err := os.Stat(filepath.Join(dest, f)); err != nil {
					t.Errorf("expected %q post-materialize, got: %v", f, err)
				}
			}
			readmeBytes, err := os.ReadFile(filepath.Join(dest, "README.md"))
			if err != nil {
				t.Fatalf("read README: %v", err)
			}
			readme := string(readmeBytes)
			for _, want := range c.readmeHas {
				if !strings.Contains(readme, want) {
					t.Errorf("README missing %q; full README:\n%s", want, readme)
				}
			}
			if !strings.Contains(stdout.String(), main.DocsURLForTemplate(c.name)) {
				t.Errorf("stdout missing docs URL; got: %q", stdout.String())
			}
		})
	}
}

// TestCmdInit_QueueWorkerQuickstartContract keeps the queue starter aligned
// with the manifest reconciler and the documented send/status path.
func TestCmdInit_QueueWorkerQuickstartContract(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "orders-worker")
	stdout, _, restore := main.SwapIO(t)
	defer restore()
	if code := main.RunCmdInit("queue-worker", dest, false, "", (*main.OsStdout), os.Stderr); code != 0 {
		t.Fatalf("runCmdInit(queue-worker) = %d; stdout=%q", code, stdout.String())
	}

	manifest, ok, err := gregalemanifest.Load(dest)
	if err != nil {
		t.Fatalf("load queue-worker manifest: %v", err)
	}
	if !ok || manifest == nil {
		t.Fatal("queue-worker starter did not produce a manifest")
	}
	if err := manifest.Validate(); err != nil {
		t.Fatalf("validate queue-worker manifest: %v", err)
	}
	if len(manifest.QueueBindings) != 1 {
		t.Fatalf("queue bindings = %d, want 1", len(manifest.QueueBindings))
	}
	binding := manifest.QueueBindings[0]
	if binding.Name != "default" || binding.QueueName != "default" || binding.Mode != "push" || binding.WorkloadClass != "http" || binding.MaxConcurrency != 1 {
		t.Fatalf("queue binding = %+v, want default push HTTP function binding", binding)
	}
	if binding.RetryPolicy == nil || binding.RetryPolicy.MaxAttempts != 3 || binding.RetryPolicy.BaseSeconds != 1 || binding.RetryPolicy.MaxSeconds != 30 || binding.RetryPolicy.JitterSeconds != 0.25 {
		t.Fatalf("retry policy = %+v, want starter defaults", binding.RetryPolicy)
	}
	if manifest.Scaling != nil {
		t.Fatalf("scaling = %+v, want no unsupported queue-depth scaling claim", manifest.Scaling)
	}

	readme, err := os.ReadFile(filepath.Join(dest, "README.md"))
	if err != nil {
		t.Fatalf("read queue-worker README: %v", err)
	}
	readmeText := string(readme)
	steps := []string{
		"gregale init --template queue-worker",
		"gregale deploy --name orders-worker",
		"gregale queue send orders-worker",
		"gregale queue status orders-worker",
		"gregale queue dlq list orders-worker",
	}
	last := -1
	for _, step := range steps {
		at := strings.Index(readmeText, step)
		if at <= last {
			t.Fatalf("README quickstart step %q is missing or out of order", step)
		}
		last = at
	}
}

// TestCmdInit_EventWorkerQuickstartContract keeps the built-in event worker
// starter aligned with the manifest validator and the documented happy path.
// The router's publish, fan-out, and DLQ behavior is covered by cmd/e2e; this
// local contract catches a broken starter before a user reaches those steps.
func TestCmdInit_EventWorkerQuickstartContract(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "invoice-worker")
	stdout, _, restore := main.SwapIO(t)
	defer restore()
	if code := main.RunCmdInit("event-worker", dest, false, "", (*main.OsStdout), os.Stderr); code != 0 {
		t.Fatalf("runCmdInit(event-worker) = %d; stdout=%q", code, stdout.String())
	}

	manifest, ok, err := gregalemanifest.Load(dest)
	if err != nil {
		t.Fatalf("load event-worker manifest: %v", err)
	}
	if !ok || manifest == nil {
		t.Fatal("event-worker starter did not produce a manifest")
	}
	if err := manifest.Validate(); err != nil {
		t.Fatalf("validate event-worker manifest: %v", err)
	}
	if len(manifest.EventTriggers) != 1 {
		t.Fatalf("event triggers = %d, want 1", len(manifest.EventTriggers))
	}
	trigger := manifest.EventTriggers[0]
	if trigger.Source != "billing.*" || trigger.Type != "invoice.paid" ||
		trigger.Filter != `{"data":{"amount":{"$gt":100}}}` {
		t.Fatalf("event trigger = %+v, want billing.* / invoice.paid / amount filter", trigger)
	}

	handler, err := os.ReadFile(filepath.Join(dest, "handler.js"))
	if err != nil {
		t.Fatalf("read event-worker handler: %v", err)
	}
	for _, want := range []string{"event_id", "source:", "type:", "statusCode: 202"} {
		if !strings.Contains(string(handler), want) {
			t.Errorf("handler missing %q", want)
		}
	}

	readme, err := os.ReadFile(filepath.Join(dest, "README.md"))
	if err != nil {
		t.Fatalf("read event-worker README: %v", err)
	}
	readmeText := string(readme)
	steps := []string{
		"gregale init --template event-worker",
		"gregale deploy --name invoice-worker",
		"gregale event publish billing.stripe invoice.paid",
		"gregale invocation list --limit 10",
		"gregale event subscription list invoice-worker",
	}
	last := -1
	for _, step := range steps {
		at := strings.Index(readmeText, step)
		if at <= last {
			t.Fatalf("README quickstart step %q is missing or out of order", step)
		}
		last = at
	}
}

// TestCmdInit_UnknownTemplate: a bad --template name fails fast
// with an actionable error message listing the available templates.
// Doesn't touch the disk — just asserts the validation error.
func TestCmdInit_UnknownTemplate(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "out")
	_, readStderr, restore := main.SwapIO(t)
	defer restore()
	code := main.RunCmdInit("not-a-real-template", dest, false, "", (*main.OsStdout), os.Stderr)
	if code != 1 {
		t.Errorf("runCmdInit(unknown) = %d, want 1", code)
	}
	got := readStderr()
	if !strings.Contains(got, "not-a-real-template") {
		t.Errorf("stderr missing the bad template name; got: %q", got)
	}
	// Must list at least the four Wave 0 PR-B templates by name so
	// the customer can see what's available.
	for _, want := range []string{"s3-uploader", "slack-bot", "rest-api-postgres", "cron-worker", "webhook-receiver", "ai-chat"} {
		if !strings.Contains(got, want) {
			t.Errorf("stderr missing template name %q; got: %q", want, got)
		}
	}
	// dest must not exist — we rejected before MkdirAll.
	if _, err := os.Stat(dest); err == nil {
		t.Errorf("dest %q should not exist after unknown-template rejection", dest)
	}
}

// TestCmdInit_NonEmptyDestination: refuses to write into an existing
// non-empty directory. The customer's existing files are load-bearing;
// overwriting silently would lose work.
func TestCmdInit_NonEmptyDestination(t *testing.T) {
	dest := t.TempDir()
	if err := os.WriteFile(filepath.Join(dest, "existing.txt"), []byte("untouchable"), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	_, _, restore := main.SwapIO(t)
	defer restore()
	code := main.RunCmdInit("s3-uploader", dest, false, "", (*main.OsStdout), os.Stderr)
	if code != 1 {
		t.Errorf("runCmdInit(non-empty dest) = %d, want 1", code)
	}
	// Existing file must still be intact.
	got, err := os.ReadFile(filepath.Join(dest, "existing.txt"))
	if err != nil {
		t.Fatalf("read existing file: %v", err)
	}
	if string(got) != "untouchable" {
		t.Errorf("existing file was modified: got %q", got)
	}
}

// TestCmdInit_CreatesMissingPath: a --path that doesn't exist yet is
// created via MkdirAll. This is the happy path for `gregale init --path=./uploader`
// on a fresh checkout.
func TestCmdInit_CreatesMissingPath(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "nested", "uploader")
	_, _, restore := main.SwapIO(t)
	defer restore()
	code := main.RunCmdInit("s3-uploader", dest, false, "", (*main.OsStdout), os.Stderr)
	if code != 0 {
		t.Errorf("runCmdInit(missing path) = %d, want 0", code)
	}
	if _, err := os.Stat(filepath.Join(dest, "handler.js")); err != nil {
		t.Errorf("expected handler.js post-materialize: %v", err)
	}
}

// TestCmdInit_CwdUnchangedByDeployChain: the --deploy chain runs
// cmdDeployTarball but must NOT mutate the caller's cwd. Plan-agent
// risk #1; we pin it via process-state inspection around the call.
//
// We don't have a way to stub cmdDeployTarball cleanly without
// refactoring the function into an injectable seam, so we exercise
// the chain against a path that will fail in cmdDeployTarball (no
// auth token configured). The failure happens AFTER cwd would have
// been captured, so any cwd mutation in our code would show up here.
func TestCmdInit_CwdUnchangedByDeployChain(t *testing.T) {
	before, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	dest := filepath.Join(t.TempDir(), "uploader")
	_, _, restore := main.SwapIO(t)
	defer restore()
	// No FAAS_TOKEN; cmdDeployTarball will hit "Not logged in" and
	// return non-zero. We're testing the cwd invariant, not the
	// deploy outcome.
	code := main.RunCmdInit("s3-uploader", dest, true, "uploader-test", (*main.OsStdout), os.Stderr)
	after, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd after: %v", err)
	}
	if before != after {
		t.Errorf("cwd changed: before=%q after=%q (runCmdInit must not chdir)", before, after)
	}
	// We expect a non-zero exit (auth failed) — but the materialized
	// files must still be on disk (the chain runs after Materialize).
	if code == 0 {
		t.Logf("deploy chain returned 0 (unexpected in test env); got code=%d", code)
	}
	if _, err := os.Stat(filepath.Join(dest, "handler.js")); err != nil {
		t.Errorf("expected handler.js post-materialize despite deploy failure: %v", err)
	}
}

// TestCmdInit_NextStepsFor: pins the per-template `gregale secrets set`
// hint text so the CLI hint and the template README stay in lockstep.
// Adding a new template means adding a case here AND adding the
// README line; this test fails if either drifts.
func TestCmdInit_NextStepsFor(t *testing.T) {
	cases := []struct {
		tpl  string
		want []string
	}{
		{"customer-platform", []string{"DATABASE_URL", "BYPASSRLS", "--platform-tenant-required", "--no-require-authn", "tools/customer.js"}},
		{"web-watch", []string{"WATCH_TOKEN", "DATABASE_URL", "MIGRATION_DATABASE_URL", "--no-require-authn", "gregale cron create", "--path /tick", "cd <dest>", "--source=worktree"}},
		{"object-storage-node", []string{"--create-only", "--secrets-file", "GREGALE_S3_ASSETS", "STORAGE_APP_TOKEN", "read_write"}},
		{"object-storage-python", []string{"object-storage-python", "--create-only", "--secrets-file", "GREGALE_S3_ASSETS", "STORAGE_APP_TOKEN", "read_write", "python"}},
		{"s3-uploader", []string{"--create-only", "s3-uploader", "S3_BUCKET", "gregale env set", "cd <dest>"}},
		{"slack-bot", []string{"--create-only", "slack-bot", "SLACK_SIGNING_SECRET", "gregale env set", "cd <dest>"}},
		{"rest-api-postgres", []string{"--create-only", "rest-api-postgres", "DATABASE_URL", "gregale env set", "cd <dest>"}},
		{"rest-api-postgres-python", []string{"--create-only", "rest-api-postgres-python", "DATABASE_URL", "MIGRATION_DATABASE_URL", "cd <dest>"}},
		{"secret-reload-node", []string{"--secrets-file", "DATABASE_URL", "gregale env rotate", "--wait-for-ack"}},
		{"cron-worker", []string{"--create-only", "cron-worker", "QSTASH_CURRENT_SIGNING_KEY", "QSTASH_NEXT_SIGNING_KEY", "UPSTASH_REDIS_REST_URL", "gregale env set", "cd <dest>"}},
		{"webhook-receiver", []string{"WEBHOOK_SECRET", "openssl rand", "gregale env set", "cd <dest>"}},
		{"ai-chat", []string{"--create-only", "ai-chat", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "gregale env set", "cd <dest>"}},
		{"web-agent", []string{"--create-only", "AGENT_SECRET", "gregale add ai", "--daily-cost", "agent.js", "cd <dest>"}},
		{"hello-node", []string{"cd <dest>", "gregale deploy"}}, // default branch
	}
	for _, c := range cases {
		t.Run(c.tpl, func(t *testing.T) {
			steps := main.NextStepsFor(c.tpl)
			joined := strings.Join(steps, "\n")
			for _, w := range c.want {
				if !strings.Contains(joined, w) {
					t.Errorf("nextStepsFor(%q) missing %q; got:\n%s", c.tpl, w, joined)
				}
			}
		})
	}
}

func TestReadSecretsFile_ParsesAndValidatesWithoutEchoingValues(t *testing.T) {
	path := filepath.Join(t.TempDir(), "deploy.secrets")
	const sensitive = "sk_live_customer_value"
	if err := os.WriteFile(path, []byte("# comment\nDATABASE_URL=postgres://user:pass@host/db?sslmode=require\nAPI_KEY="+sensitive+"\n"), 0o600); err != nil {
		t.Fatalf("write secrets file: %v", err)
	}
	pairs, err := main.ReadSecretsFile(path)
	if err != nil {
		t.Fatalf("readSecretsFile() error = %v", err)
	}
	if len(pairs) != 2 || pairs[1].Value != sensitive {
		t.Fatalf("parsed pairs = %#v, want two pairs with the original value", pairs)
	}

	badPath := filepath.Join(t.TempDir(), "bad.secrets")
	if err := os.WriteFile(badPath, []byte("DATABASE_URL=one\nDATABASE_URL=two\n"), 0o600); err != nil {
		t.Fatalf("write duplicate secrets file: %v", err)
	}
	badErr := func() error {
		_, err := main.ReadSecretsFile(badPath)
		return err
	}()
	if badErr == nil || !strings.Contains(badErr.Error(), "duplicate secret key DATABASE_URL") || strings.Contains(badErr.Error(), "two") {
		t.Errorf("duplicate error = %v, want key-only diagnostic without a value", badErr)
	}
}

func TestValidateTemplateSecrets(t *testing.T) {
	tests := []struct {
		tpl   string
		pairs []main.SecretsPair
		want  string
		noErr bool
	}{
		{tpl: "object-storage-node", want: "missing required secret(s): STORAGE_APP_TOKEN"},
		{tpl: "object-storage-python", want: "missing required secret(s): STORAGE_APP_TOKEN"},
		{tpl: "object-storage-python", pairs: []main.SecretsPair{{Key: "STORAGE_APP_TOKEN", Value: strings.Repeat("a", 48)}}, noErr: true},
		{tpl: "object-storage-node", pairs: []main.SecretsPair{{Key: "STORAGE_APP_TOKEN", Value: strings.Repeat("a", 48)}}, noErr: true},
		{tpl: "customer-platform", want: "missing required secret(s): DATABASE_URL"},
		{tpl: "web-watch", want: "missing required secret(s): WATCH_TOKEN"},
		{tpl: "web-watch", pairs: []main.SecretsPair{{Key: "WATCH_TOKEN", Value: "short"}}, want: "at least 32"},
		{tpl: "web-watch", pairs: []main.SecretsPair{{Key: "WATCH_TOKEN", Value: strings.Repeat("x", 32)}}, noErr: true},
		{tpl: "customer-platform", pairs: []main.SecretsPair{{Key: "DATABASE_URL", Value: "postgres://host/db?sslmode=require"}}, noErr: true},
		{tpl: "s3-uploader", pairs: []main.SecretsPair{{Key: "S3_BUCKET", Value: "bucket"}}, want: "S3_REGION"},
		{tpl: "secret-reload-node", pairs: []main.SecretsPair{{Key: "DATABASE_URL"}}, want: "missing required secret(s): DATABASE_URL"},
		{tpl: "secret-reload-node", pairs: []main.SecretsPair{{Key: "DATABASE_URL", Value: "postgres://host/db?sslmode=require"}}, noErr: true},
		{tpl: "s3-uploader", pairs: []main.SecretsPair{{Key: "S3_BUCKET", Value: "bucket"}, {Key: "S3_REGION", Value: "region"}, {Key: "S3_ACCESS_KEY_ID", Value: "access"}, {Key: "S3_SECRET_ACCESS_KEY", Value: "secret"}}, noErr: true},
		{tpl: "ai-chat", pairs: []main.SecretsPair{{Key: "OPENAI_API_KEY"}, {Key: "ANTHROPIC_API_KEY"}}, want: "exactly one"},
		{tpl: "ai-chat", pairs: []main.SecretsPair{{Key: "GREGALE_AI_INTEGRATION_ID", Value: "6f0e"}, {Key: "GREGALE_AI_PROVIDER", Value: "anthropic"}}, noErr: true},
		{tpl: "ai-chat", pairs: []main.SecretsPair{{Key: "GREGALE_AI_INTEGRATION_ID", Value: "6f0e"}, {Key: "GREGALE_AI_PROVIDER", Value: "gemini"}}, want: "GREGALE_AI_PROVIDER"},
		{tpl: "ai-chat", pairs: []main.SecretsPair{{Key: "GREGALE_AI_INTEGRATION_ID", Value: "6f0e"}, {Key: "GREGALE_AI_PROVIDER", Value: "openai"}, {Key: "OPENAI_API_KEY", Value: "sk"}}, want: "must not also set"},
	}
	for _, tc := range tests {
		t.Run(tc.tpl+tc.want, func(t *testing.T) {
			err := main.ValidateTemplateSecrets(tc.tpl, tc.pairs)
			if tc.noErr {
				if err != nil {
					t.Fatalf("validateTemplateSecrets() error = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("validateTemplateSecrets() error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

// TestCmdInit_HelpFlagShowsDocs: the --help branch of cmdInit prints
// usage + the docs URL via PrintUsage. The flag package prints its
// own usage on Parse failure when --help is supplied, but the
// "missing --template" / "missing --path" branches go through our
// PrintUsage wrapper.
func TestCmdInit_HelpFlagShowsDocs(t *testing.T) {
	_, readStderr, restore := main.SwapIO(t)
	defer restore()
	code := main.CmdInit([]string{"--template=s3-uploader"}) // missing --path
	if code != 1 {
		t.Errorf("cmdInit(missing --path) = %d, want 1", code)
	}
	got := readStderr()
	if !strings.Contains(got, "--template") || !strings.Contains(got, "--path") {
		t.Errorf("usage missing flags; got: %q", got)
	}
	if !strings.Contains(got, main.DocsSiteURL) {
		t.Errorf("usage missing docs URL; got: %q", got)
	}
}

// TestCmdInit_RejectsPositional: any positional after flags is rejected.
// Defensive — `gregale init foo bar` should not silently pass.
func TestCmdInit_RejectsPositional(t *testing.T) {
	_, _, restore := main.SwapIO(t)
	defer restore()
	code := main.CmdInit([]string{"--template=s3-uploader", "--path=/tmp/x", "extra-positional"})
	if code != 1 {
		t.Errorf("cmdInit(positional) = %d, want 1", code)
	}
}

// TestCheckDestEmpty: the helper that drives the non-empty-dest
// rejection. Edge cases: missing path (fine), empty path (fine),
// populated path (rejection).
func TestCheckDestEmpty(t *testing.T) {
	t.Run("missing path is fine", func(t *testing.T) {
		err := main.CheckDestEmpty(filepath.Join(t.TempDir(), "does-not-exist"))
		if err != nil {
			t.Errorf("missing path: got %v, want nil", err)
		}
	})
	t.Run("empty path is fine", func(t *testing.T) {
		err := main.CheckDestEmpty(t.TempDir())
		if err != nil {
			t.Errorf("empty path: got %v, want nil", err)
		}
	})
	t.Run("populated path is rejected", func(t *testing.T) {
		d := t.TempDir()
		if err := os.WriteFile(filepath.Join(d, "x"), []byte("y"), 0o644); err != nil {
			t.Fatalf("seed: %v", err)
		}
		err := main.CheckDestEmpty(d)
		if err == nil {
			t.Errorf("populated path: got nil, want error")
		} else if !strings.Contains(err.Error(), "not empty") {
			t.Errorf("error message should say 'not empty'; got: %v", err)
		}
	})
}

// TestCmdInit_List_GroupsByCategory: `gregale init --list` short-circuits
// before materialization and renders the 18 templates grouped by
// category. Pins both the group ordering (templates.CategoryOrder) and
// the per-category content (CategoryFor). A future template addition
// must add a Names entry, a CategoryFor case, and (if it's a new group)
// a CategoryOrder entry — this test fails if any of the three drift.
func TestCmdInit_List_GroupsByCategory(t *testing.T) {
	var buf bytes.Buffer
	if code := main.RunCmdInitList(&buf); code != 0 {
		t.Fatalf("runCmdInitList = %d, want 0", code)
	}
	out := buf.String()
	// Order: hello → function → event-driven → stateless-contract → ai → mcp (the pinned
	// CategoryOrder). Find each header line; assert relative order.
	idx := map[string]int{
		"hello":              strings.Index(out, "hello ("),
		"function":           strings.Index(out, "function ("),
		"event-driven":       strings.Index(out, "event-driven ("),
		"stateless-contract": strings.Index(out, "stateless-contract ("),
		"ai":                 strings.Index(out, "ai ("),
		"mcp":                strings.Index(out, "mcp ("),
	}
	for k, i := range idx {
		if i < 0 {
			t.Errorf("missing category header %q in --list output:\n%s", k, out)
		}
	}
	if idx["hello"] >= idx["function"] || idx["function"] >= idx["event-driven"] || idx["event-driven"] >= idx["stateless-contract"] || idx["stateless-contract"] >= idx["ai"] || idx["ai"] >= idx["mcp"] {
		t.Errorf("category order drift: %v\noutput:\n%s", idx, out)
	}
	// Spot-check expected contents under each category so a future
	// CategoryFor mis-classification can't ship silently.
	wantPerCat := map[string][]string{
		"hello":              {"hello-node", "hello-python", "hello-go"},
		"function":           {"function-node", "function-python", "function-go", "function-node24", "function-python313", "function-rust", "cron-example"},
		"event-driven":       {"event-worker", "queue-worker"},
		"stateless-contract": {"s3-uploader", "slack-bot", "rest-api-postgres", "cron-worker", "webhook-receiver", "secret-reload-node", "customer-platform"},
		"ai":                 {"ai-chat", "web-agent"},
		"mcp":                {"mcp-node", "mcp-node-tasks", "mcp-go", "mcp-go-tasks", "mcp-python", "mcp-python-tasks", "web-watch"},
	}
	for cat, names := range wantPerCat {
		for _, n := range names {
			needle := "\n  " + n + " "
			if !strings.Contains(out, needle) {
				t.Errorf("category %q missing template %q (looked for %q); output:\n%s", cat, n, needle, out)
			}
		}
	}
	// Trailing docs link so the customer lands on the canonical page.
	if !strings.Contains(out, main.CliDocsURL) {
		t.Errorf("--list missing docs URL; output:\n%s", out)
	}
}

// TestCmdInit_ListShortCircuits: `--list` must skip the validation
// paths that run when --template / --path are required. A bare
// `gregale init --list` (no other args) must succeed even though
// --template and --path are unset.
func TestCmdInit_ListShortCircuits(t *testing.T) {
	var stdout bytes.Buffer
	oldOut := (*main.OsStdout)
	(*main.OsStdout) = &stdout
	defer func() { (*main.OsStdout) = oldOut }()
	if code := main.CmdInit([]string{"--list"}); code != 0 {
		t.Errorf("cmdInit --list = %d, want 0", code)
	}
	if !strings.Contains(stdout.String(), "hello") {
		t.Errorf("cmdInit --list stdout missing category header; got: %q", stdout.String())
	}
}

// TestTemplates_CategoryForCoversAllNames: every entry in templates.Names
// must have a non-empty CategoryFor — an empty category would render
// as an ungrouped row in `gregale init --list` (silently dropped by the
// runCmdInitList loop). This pins the contract: "adding a template
// means a new entry in BOTH Names AND CategoryFor".
func TestTemplates_CategoryForCoversAllNames(t *testing.T) {
	for _, n := range templates.Names {
		if cat := templates.CategoryFor(n); cat == "" {
			t.Errorf("templates.CategoryFor(%q) = \"\", want a category; missing switch arm", n)
		}
	}
	// And the reverse: every CategoryOrder entry must classify at
	// least one name (else the order contains an empty bucket).
	for _, cat := range templates.CategoryOrder {
		has := false
		for _, n := range templates.Names {
			if templates.CategoryFor(n) == cat {
				has = true
				break
			}
		}
		if !has {
			t.Errorf("templates.CategoryOrder contains %q but no template classifies under it", cat)
		}
	}
}

func TestRequestHandlingTemplatesDoNotEchoOrLogRequestSecrets(t *testing.T) {
	checks := map[string][]string{
		"function-node/handler.js":      {"{ event,", "JSON.stringify(event)", "body_preview"},
		"function-node24/handler.js":    {"{ event,", "JSON.stringify(event)", "body_preview"},
		"function-python/handler.py":    {"extra={\"event\"", "json.dumps(event)", "body_preview"},
		"function-python313/handler.py": {"extra={\"event\"", "json.dumps(event)", "body_preview"},
		"function-go/handler.go":        {"json.Marshal(env)", "BodyB64: env.BodyB64", "Headers: env.Headers"},
		"webhook-receiver/handler.js":   {"Object.entries(req.headers)", "body_preview", "headers,"},
		"cron-worker/handler.js":        {"payload,", "received: payload", "raw: rawBody"},
	}
	for name, forbidden := range checks {
		body, err := templates.FS.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		for _, needle := range forbidden {
			if strings.Contains(string(body), needle) {
				t.Errorf("%s contains unsafe full-request pattern %q", name, needle)
			}
		}
	}
}

func TestTemplateDocsMatchTemplatePurpose(t *testing.T) {
	wants := map[string]string{
		"function-node":      main.FunctionsDocsURL,
		"hello-node":         main.DeployFromSourceDocsURL,
		"cron-example":       main.EventDrivenDocsURL,
		"s3-uploader":        main.StorageDocsURL,
		"secret-reload-node": main.SecretsDocsURL,
		"customer-platform":  main.DeployFromSourceDocsURL,
	}
	// Unlisted templates (operator previews, dark launches such as auth) have
	// no customer guide to point at.
	for _, name := range templates.ListedNames() {
		got := main.DocsURLForTemplate(name)
		if got == "" || got == main.CliDocsURL {
			t.Errorf("docsURLForTemplate(%q) = %q, want a template-specific guide", name, got)
		}
	}
	for name, want := range wants {
		if got := main.DocsURLForTemplate(name); got != want {
			t.Errorf("docsURLForTemplate(%q) = %q, want %q", name, got, want)
		}
	}
}

// TestCmdInit_PreservesStdoutBytes: the package-level osStdout seam
// is what runCmdInit's caller uses — but runCmdInit also takes its
// own stdout parameter. This test pins the rule that the parameter
// is what gets written to (not the seam). When the test passes
// `&bytes.Buffer{}` as stdout, the seam's value shouldn't matter.
// (When the CLI's real `cmdInit` calls runCmdInit, it passes
// `osStdout`, so this doesn't matter in production — but the unit
// test must keep the contract.)
func TestCmdInit_PreservesStdoutBytes(t *testing.T) {
	var captured bytes.Buffer
	dest := filepath.Join(t.TempDir(), "s3")
	// Pass an explicit buffer as stdout; the osStdout seam is left
	// untouched by this test (set to a throwaway buf so we can detect
	// if the implementation accidentally writes there).
	throwaway := &bytes.Buffer{}
	oldOut := (*main.OsStdout)
	(*main.OsStdout) = throwaway
	defer func() { (*main.OsStdout) = oldOut }()
	code := main.RunCmdInit("s3-uploader", dest, false, "", &captured, os.Stderr)
	if code != 0 {
		t.Fatalf("runCmdInit = %d, want 0; captured=%q", code, captured.String())
	}
	if !strings.Contains(captured.String(), main.StorageDocsURL) {
		t.Errorf("explicit stdout buffer missing docs URL; got: %q", captured.String())
	}
	if throwaway.Len() != 0 {
		t.Errorf("osStdout seam was written to (%d bytes); should be untouched when explicit stdout is passed", throwaway.Len())
	}
}

type templateSecretsApps struct {
	err   error
	calls int
}

func (a *templateSecretsApps) GetApp(context.Context, string) (api.AppResponse, error) {
	a.calls++
	return api.AppResponse{}, a.err
}

// TestRequireTemplateSecretsBeforeFirstStart pins H9-164: a first deploy of a
// template that cannot start without secrets is refused before the build
// instead of failing after it (7.6 minutes for ai-chat on production-us).
func TestRequireTemplateSecretsBeforeFirstStart(t *testing.T) {
	notFound := &main.APIError{Problem: api.Problem{Status: http.StatusNotFound}}
	unavailable := &main.APIError{Problem: api.Problem{Status: http.StatusServiceUnavailable}}
	cases := []struct {
		name        string
		tpl         string
		secretsFile string
		createOnly  bool
		lookupErr   error
		wantErr     bool
		wantLookup  bool
		wantRemedy  string
	}{
		{name: "ai-chat first deploy without secrets", tpl: "ai-chat", lookupErr: notFound, wantErr: true, wantLookup: true},
		{name: "rest-api-postgres first deploy without secrets", tpl: "rest-api-postgres", lookupErr: notFound, wantErr: true, wantLookup: true},
		// Prod hunt r35: the migration app failed in its release task.
		{name: "data-api-starter first deploy without a migration binding", tpl: "data-api-starter", lookupErr: notFound, wantErr: true, wantLookup: true,
			wantRemedy: "gregale postgres attach <database> demo --access migration --env MIGRATION_DATABASE_URL"},
		// Prod hunt r41: a secrets file does not attach the bucket; the app
		// crashed on startup_unavailable.
		{name: "object-storage-node first deploy with secrets but no bucket", tpl: "object-storage-node", secretsFile: "/tmp/s", lookupErr: notFound, wantErr: true, wantLookup: true,
			wantRemedy: "gregale add bucket assets --app demo"},
		{name: "data-api-starter with a secrets file still needs its binding", tpl: "data-api-starter", secretsFile: "/tmp/s", lookupErr: notFound, wantErr: true, wantLookup: true,
			wantRemedy: "gregale postgres attach"},
		{name: "existing storage app may already hold its bucket", tpl: "object-storage-node", secretsFile: "/tmp/s", wantLookup: true},
		{name: "existing app may already hold secrets", tpl: "ai-chat", wantLookup: true},
		{name: "lookup failure keeps the old behaviour", tpl: "ai-chat", lookupErr: unavailable, wantLookup: true},
		{name: "secrets file supplied", tpl: "ai-chat", secretsFile: "/tmp/s", lookupErr: notFound},
		{name: "create-only reserves the app", tpl: "ai-chat", createOnly: true, lookupErr: notFound},
		{name: "template without required secrets", tpl: "hello-node", lookupErr: notFound},
		{name: "not a template deploy", lookupErr: notFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			apps := &templateSecretsApps{err: tc.lookupErr}
			err := main.RequireTemplateSecretsBeforeFirstStart(context.Background(), apps, tc.tpl, tc.secretsFile, tc.createOnly, "demo")
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, want error %v", err, tc.wantErr)
			}
			if (apps.calls > 0) != tc.wantLookup {
				t.Fatalf("app lookups = %d, want lookup %v", apps.calls, tc.wantLookup)
			}
			remedy := tc.wantRemedy
			if remedy == "" {
				remedy = "--secrets-file"
			}
			if tc.wantErr && !strings.Contains(err.Error(), remedy) {
				t.Fatalf("err = %v, want the %s remedy", err, remedy)
			}
		})
	}
}

// A migration binding comes from `postgres attach`, never a secrets file, so a
// data-api-starter deploy's secrets file need not name it (review of r35).
func TestValidateTemplateSecretsLeavesBindingsOut(t *testing.T) {
	if err := main.ValidateTemplateSecrets("data-api-starter", nil); err != nil {
		t.Fatalf("data-api-starter secrets file refused: %v", err)
	}
}
