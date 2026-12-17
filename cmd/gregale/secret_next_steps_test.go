package main_test

import (
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

// A secret change in a non-production scope (here never deployed) must not
// point at `app restart --fresh`, which restarts every workload of the app;
// production keeps that hint.
func TestSecretNextStepsRestartHintFollowsScope(t *testing.T) {
	for _, tc := range []struct {
		scope, want, notWant string
	}{
		{scope: "", want: "app restart demo --fresh --wait", notWant: "picks this up"},
		{scope: "production", want: "app restart demo --fresh --wait", notWant: "picks this up"},
		{scope: "e2e-vault", want: "Scope e2e-vault picks this up on its next cold boot", notWant: "app restart"},
	} {
		t.Run("scope="+tc.scope, func(t *testing.T) {
			stdout, _, restore := main.SwapIO(t)
			defer restore()
			main.PrintSecretUpdateNextSteps("demo", tc.scope, "", "KEY")
			out := stdout.String()
			if !strings.Contains(out, tc.want) || strings.Contains(out, tc.notWant) {
				t.Fatalf("stdout = %q", out)
			}
		})
	}
}
