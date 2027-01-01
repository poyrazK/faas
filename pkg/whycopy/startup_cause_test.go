package whycopy_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/whycopy"
)

const crashPrefix = "sched: prime: cold boot: app_startup_crash: workload stopped during startup (guest 8c66 exited before becoming ready): "

// Outputs are shortened from production failures of 2026-12.
func TestStartupCrashCauseNamesTheCause(t *testing.T) {
	const loop = "\nguest-init: app crash-looped after 3 restart(s): run [sh -c uvicorn api:app]: exit status 3"
	for name, tc := range map[string]struct {
		output   string
		crash    whycopy.StartupCrash
		why, fix string
	}{
		"python raise": {output: "Traceback (most recent call last):\nFile \"/app/api.py\", line 9, in <module>\nRuntimeError: SUPABASE_URL is required in production\nERROR:    Application startup failed. Exiting.",
			why: "requires SUPABASE_URL", fix: "`gregale env set --app <slug> SUPABASE_URL=<value>`"},
		"required to run": {output: "RuntimeError: PRIVATE_AUTH_DATABASE_URL is required to run database migrations.", why: "requires PRIVATE_AUTH_DATABASE_URL"},
		"requires NAME":   {output: "RuntimeError: Production requires AUTH_PUBLIC_BASE_URL to be the public HTTPS origin without a path", why: "requires AUTH_PUBLIC_BASE_URL"},
		"django":          {output: "django.core.exceptions.ImproperlyConfigured: DJANGO_SECRET_KEY is not set. Copy .env.example to .env in the project folder.", why: "requires DJANGO_SECRET_KEY"},
		"keyerror":        {output: "Traceback (most recent call last):\n  File \"/app/main.py\", line 4, in <module>\n    url = os.environ[\"DATABASE_URL\"]\n  File \"<frozen os>\", line 714, in __getitem__\nKeyError: 'DATABASE_URL'", why: "requires DATABASE_URL"},
		"node":            {output: "Error: Missing required environment variable: SESSION_SECRET\nat Object.<anonymous> (/app/server.js:3:9)", why: "requires SESSION_SECRET"},
		"shell":           {output: "/entrypoint.sh: line 4: UUID: UUID not set", why: "requires UUID"},
		"first line":      {output: "SESSION_SECRET must be set", why: "requires SESSION_SECRET"},
		"preview": {output: "RuntimeError: SUPABASE_URL is required in production", crash: whycopy.StartupCrash{App: "shop", Scope: "pr-preview", Preview: true}, why: "for previews",
			fix: "`gregale env set --app shop --env pr-preview SUPABASE_URL=<value>`"},
		"sqlalchemy none": {output: "sqlalchemy.exc.ArgumentError: Expected string or URL object, got None\nERROR:    Application startup failed. Exiting.", why: "with no address"},
		"warning is not the cause": {output: "WEBAPP_URL not set: opening a free https tunnel...\nTraceback (most recent call last):\nPermissionError: [Errno 13] Permission denied: '/data/data'",
			why: "access to /data/data", fix: "/tmp"},
		"unreadable file":     {output: "Error: EACCES: permission denied, open '/app/config.json'", why: "access to /app/config.json", fix: "COPY --chown"},
		"instruction":         {output: "Error: no database. Set the DATABASE_URL environment variable", why: "requires DATABASE_URL"},
		"decouple":            {output: "decouple.UndefinedValueError: SECRET_KEY not found. Declare it as envvar or define a default value.", why: "requires SECRET_KEY"},
		"instruction only":    {output: "Error: Set the DATABASE_URL environment variable", why: "requires DATABASE_URL"},
		"example value":       {output: "Error: DATABASE_URL is required (e.g. DATABASE_URL=postgres://x)", why: "requires DATABASE_URL"},
		"not found":           {output: "Error: DATABASE_URL is required but was not found", why: "requires DATABASE_URL"},
		"go panic":            {output: "REDIS_URL is not set\npanic: DATABASE_URL must be set\n\ngoroutine 1 [running]:", why: "requires DATABASE_URL"},
		"rust panic":          {output: "thread 'main' panicked at src/main.rs:5:10:\nDATABASE_URL must be set: NotPresent", why: "requires DATABASE_URL"},
		"set to yours":        {output: "Error: DATABASE_URL is required. Set DATABASE_URL to your connection string", why: "requires DATABASE_URL"},
		"please set to yours": {output: "Error: Please set DATABASE_URL to your Postgres connection string", why: "requires DATABASE_URL"},
		"log error":           {output: "[ERROR] DATABASE_URL must be set\nshutting down", why: "requires DATABASE_URL"},
		"suppressed": {output: "STRIPE_KEY must be set", crash: whycopy.StartupCrash{App: "shop", Scope: "staging", Environment: "staging", Suppressed: []string{"STRIPE_KEY"}}, why: "staging environment is set to keep",
			fix: "`gregale env ref set --app shop --environment staging STRIPE_KEY=secret:STRIPE_KEY`"},
		"environment alias": {output: "STRIPE_KEY must be set", crash: whycopy.StartupCrash{Scope: "staging", Refs: map[string]string{"STRIPE_KEY": "STRIPE_STAGING"}}, why: "read from the secret STRIPE_STAGING",
			fix: "--env staging STRIPE_STAGING=<value>"},
		"value error":          {output: "ValueError: OPENAI_API_KEY is required", why: "requires OPENAI_API_KEY"},
		"gunicorn sign-off":    {output: "RuntimeError: SUPABASE_URL is required\n[2026-12-22 10:00:00 +0000] [7] [ERROR] Worker (pid:8) exited with code 3\n[ERROR] Reason: Worker failed to boot.", why: "requires SUPABASE_URL"},
		"npm sign-off":         {output: "Error: SUPABASE_URL is required\n    at x (/app/a.js:1:1)\nnpm error Lifecycle script `start` failed with error:\nnpm error code 1", why: "requires SUPABASE_URL"},
		"path names a default": {output: "Error: EACCES: permission denied, open '/app/default.conf'", why: "access to /app/default.conf"},
		"node build output":    {output: "Error: Cannot find module '/app/dist/index.js'", why: "a file of your app", fix: "tsc"},
		"node own file":        {output: "Error: Cannot find module './config'\nRequire stack:\n- /app/server.js", why: "a file of your app", fix: "committed"},
		"node nested module":   {output: "Error: Cannot find module '/app/node_modules/x/y.mjs'", why: "/app/node_modules/x/y.mjs", fix: "package.json"},
		"long start path": {output: "guest-init: run [x]: fork/exec /home/app/deployments/production/services/gateway/bin/entrypoint.sh: permission denied", why: "not marked executable",
			fix: "RUN chmod +x /home/app/deployments/production/services/gateway/bin/entrypoint.sh`"},
		"not granted": {output: "STRIPE_KEY must be set", crash: whycopy.StartupCrash{ListedOnly: true, Refs: map[string]string{"DATABASE_URL": "DATABASE_URL"}}, why: "env_secrets does not list it",
			fix: "add `STRIPE_KEY: secret:STRIPE_KEY` to env_secrets"},
		"granted alias": {output: "STRIPE_KEY must be set", crash: whycopy.StartupCrash{ListedOnly: true, Refs: map[string]string{"STRIPE_KEY": "STRIPE_LIVE"}}, why: "read from the secret STRIPE_LIVE",
			fix: "`gregale env set --app <slug> STRIPE_LIVE=<value>`"},
		"environment": {output: "STRIPE_KEY must be set", crash: whycopy.StartupCrash{Scope: "staging"}, why: "in its staging environment",
			fix: "`gregale env set --app <slug> --env staging STRIPE_KEY=<value>`"},
		"nginx":             {output: "nginx: [emerg] mkdir() \"/var/cache/nginx/client_temp\" failed (13: Permission denied)", why: "/var/cache/nginx/client_temp"},
		"sh create":         {output: "/app/entrypoint.sh: line 12: can't create config.json: Permission denied", why: "config.json"},
		"busybox mkdir":     {output: "mkdir: can't create directory '/etc/xray': Permission denied", why: "/etc/xray"},
		"not executable":    {output: "guest-init: app restart (restart 1/3 policy=on-failure): run [/app/entrypoint.sh]: fork/exec /app/entrypoint.sh: permission denied", why: "not marked executable", fix: "chmod +x /app/entrypoint.sh"},
		"python module":     {output: "ModuleNotFoundError: No module named 'guest_generator'", why: `"guest_generator"`, fix: "requirements.txt"},
		"node module":       {output: "Error: Cannot find module 'express'\nRequire stack:\n- /app/server.js", why: `"express"`, fix: "trace_dependencies: false"},
		"clean exit":        {output: "guest-init: app exited cleanly (status 0, policy=on-failure); a clean exit is not restarted; " + api.StartupCleanExitMarker, why: "nothing crashed", fix: "execution_mode: worker"},
		"clean exit python": {output: "guest-init: " + api.StartupCleanExitMarker, why: "nothing crashed", fix: "add gunicorn (Flask) or uvicorn (FastAPI)"},
		"schema denied":     {output: "error: permission denied for schema public", why: "refused a schema change", fix: "MIGRATION_DATABASE_URL"},
	} {
		t.Run(name, func(t *testing.T) {
			tc.crash.Output = crashPrefix + tc.output + loop
			why, fix := whycopy.StartupCrashCause(tc.crash)
			if !strings.Contains(why, tc.why) || !strings.Contains(fix, tc.fix) {
				t.Fatalf("why = %q\nfix = %q\nwant %q and %q", why, fix, tc.why, tc.fix)
			}
			if len(why) > 512 {
				t.Fatalf("why is %d bytes, over the CLI's 512", len(why))
			}
		})
	}
}

// A wrong cause is worse than none: it sends an agent to change a variable
// that has nothing to do with the crash.
func TestStartupCrashCauseStaysSilentWithoutEvidence(t *testing.T) {
	for name, output := range map[string]string{
		"other error":              "ValueError: could not convert string to float: 'x'",
		"error after a notice":     "CACHE_URL is not set\nValueError: bad port",
		"default taken":            "LOG_LEVEL not set, using default INFO\nboom",
		"data key":                 "KeyError: 'USD'",
		"data column":              "Traceback (most recent call last):\n  File \"/app/load.py\", line 7, in <module>\n    row['ORDER_ID']\nKeyError: 'ORDER_ID'",
		"notice then go panic":     "REDIS_URL is not set\npanic: listen tcp :8080: bind: address already in use",
		"notice then rust panic":   "SENTRY_DSN not set\nthread 'main' panicked at src/main.rs:9:5:\nport in use",
		"notice then db error":     "SENTRY_DSN not set\npsycopg2.errors.UndefinedTable: relation \"users\" does not exist",
		"notice then go log.Fatal": "SENTRY_DSN is not set\n2026/12/22 10:00:00 listen tcp :8080: bind: address already in use",
		"notice then log error":    "SENTRY_DSN is not set\n[ERROR] failed to connect to postgres",
		"notice then java error":   "SENTRY_DSN is not set\nException in thread \"main\" java.lang.IllegalStateException: port in use\n\tat com.x.Main.main(Main.java:5)",
		"notice then segfault":     "SENTRY_DSN is not set\nSegmentation fault",
		"js identifier":            "ReferenceError: API_URL is not defined",
		"python identifier":        "NameError: name 'API_URL' is not defined",
		"database row":             "psycopg2.errors.NotNullViolation: missing ORDER_ID",
		"set to a value":           "Set NODE_ENV to production",
		"survived write":           "mkdir: can't create directory '/var/log/app': Permission denied\n2026/12/22 10:00:00 listen tcp :8080: bind: address already in use",
		"survived module":          "optional tracing disabled: Cannot find module 'dd-trace'\n[ERROR] failed to connect to postgres",
		"earlier error":            "[ERROR] SENTRY_DSN is not set\n[ERROR] failed to connect to postgres",
		"data value":               "ValueError: ORDER_ID is required",
		"response field":           "Error: STATUS_CODE missing in response",
		"null column":              "ERROR: null value in column USER_ID is required",
		"http error":               "requests.exceptions.HTTPError: 400 GRANT_TYPE is required",
		"helper not executable":    "warn: fork/exec /app/bin/helper: permission denied, continuing\npanic: boom",
		"settings list":            "config NODE_ENV=production SENTRY_DSN missing",
		"data word":                "TypeError: JSON is required",
		"node error code":          "code: 'ERR_REQUIRED_ARG' missing ERR_INVALID_ARG",
		"table grant":              "error: permission denied for table users",
		"reported as set":          "NODE_ENV is set to production\nSegmentation fault",
		"status line":              "DATABASE_URL: set\npanic: boom",
		"success line":             "Successfully set NODE_ENV",
		"assignment":               "Set NODE_ENV=production",
		"other word":               "Offset MAX_CONN reached",
		"unrelated clean wording":  "all done",
		"system binary":            "guest-init: app restart (restart 1/3 policy=on-failure): run [/bin/busybox sh /app/entrypoint.sh]: fork/exec /bin/busybox: permission denied",
	} {
		t.Run(name, func(t *testing.T) {
			if why, fix := whycopy.StartupCrashCause(whycopy.StartupCrash{Output: crashPrefix + output}); why != "" || fix != "" {
				t.Fatalf("got why %q fix %q, want none", why, fix)
			}
		})
	}
}

// error_why is mailed and sent to webhooks: only names and paths may leave
// the output, never a value on the same line.
func TestStartupCrashCauseLeavesValuesOut(t *testing.T) {
	why, fix := whycopy.StartupCrashCause(whycopy.StartupCrash{Output: "RuntimeError: API_TOKEN is required, got 'sk_live_abc123'"})
	if !strings.Contains(why, "API_TOKEN") || strings.Contains(why+fix, "sk_live") {
		t.Fatalf("why = %q fix = %q", why, fix)
	}
}

func TestExplain(t *testing.T) {
	v := whycopy.Values{App: "shop", Deployment: "dep-1"}
	if hint, why, fix := whycopy.Explain(api.CodeDeploymentSmokeFailed, "502", "", "", "", v); hint == "" || why == "" || !strings.Contains(fix, "gregale logs shop") {
		t.Fatalf("coded failure left unexplained: %q %q %q", hint, why, fix)
	}
	if hint, why, fix := whycopy.Explain(api.CodeBuildFailed, "", "", "mine", "see `gregale logs <slug> --deployment <id>`", v); hint != "" || why != "mine" || fix != "see `gregale logs shop --deployment dep-1`" {
		t.Fatalf("caller's prose changed: %q %q %q", hint, why, fix)
	}
	if hint, why, fix := whycopy.Explain("no_such_code", "", "", "", "", v); hint+why+fix != "" {
		t.Fatalf("unknown code explained: %q %q %q", hint, why, fix)
	}
}
