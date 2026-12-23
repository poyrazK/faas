package mailoutbox

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/whycopy"
)

// Most fixes are longer than one diagnostic, and the email dropped them whole.
func TestDeploymentFailureFixKeepsTheFirstStep(t *testing.T) {
	const crash = "workload stopped during startup (guest g exited before becoming ready): "
	for output, want := range map[string]string{
		"RuntimeError: SUPABASE_URL is required in production":                    "gregale env set --app shop SUPABASE_URL=<value>",
		"RuntimeError: DJANGO_SECRET_KEY is not set":                              "gregale env set --app shop DJANGO_SECRET_KEY=<value>",
		"ModuleNotFoundError: No module named 'flask'":                            "requirements.txt",
		"Error: Cannot find module 'express'":                                     "package.json",
		"PermissionError: [Errno 13] Permission denied: '/data'":                  "COPY --chown",
		"error: permission denied for schema public":                              "MIGRATION_DATABASE_URL",
		"guest-init: app exited cleanly; " + api.StartupCleanExitMarker:           "foreground",
		"guest-init: run [/app/run.sh]: fork/exec /app/run.sh: permission denied": "chmod +x /app/run.sh",
	} {
		_, fix := whycopy.StartupCrashCause(whycopy.StartupCrash{Output: crash + output, App: "shop"})
		got := deploymentFailureFix(fix)
		if !strings.Contains(got, want) {
			t.Errorf("%s: emailed fix = %q, want %q (stored %q)", output, got, want, fix)
		}
		if deploymentFailureDiagnostic(got) != got {
			t.Errorf("%s: emailed fix %q does not survive the check at sending", output, got)
		}
	}
	for _, code := range []string{api.CodeDeployFailed, api.CodeBuildTimeout} {
		_, _, fix := whycopy.Explain(code, "", "", "", "", whycopy.Values{App: "shop", Deployment: "d"})
		if deploymentFailureFix(fix) == "" {
			t.Errorf("%s: no fix in the email, stored %q", code, fix)
		}
	}
	if got := deploymentFailureFix(strings.Repeat("x", api.InternalMailDeploymentFailedDiagnosticMaxBytes+1)); got != "" {
		t.Errorf("an oversized step was cut: %q", got)
	}
}
