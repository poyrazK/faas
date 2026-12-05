package main

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

// appSlugForDeploymentID answers an app slug passed where a deployment ID
// belongs. `canary gate h14-py` reached the API and came back 503 on
// production-us rc.294 (Hunt 14 H14-65).
func appSlugForDeploymentID(command, arg string) (int, bool) {
	if _, err := uuid.Parse(arg); err == nil || !api.ValidAppSlug(arg) {
		return 0, false
	}
	return printErr("Deployment ID required", fmt.Errorf(
		"gregale %s takes a deployment ID, not an app; list %s's deployments with `gregale release list %s`", command, arg, arg)), true
}

func cmdCanaryProfileGate(args []string) int {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return printErr("Usage", fmt.Errorf("gregale release canary evidence DEPLOYMENT_ID [--json]"))
	}
	if code, ok := appSlugForDeploymentID("canary gate", args[0]); ok {
		return code
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.GetProfileCanaryGate(context.Background(), args[0])
	if err != nil {
		return printErr("Could not read profiling gate", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if _, err := fmt.Fprintf(osStdout, "Profiling gate: %s · policy %d · stage %d\n%s\n", out.Status, out.PolicyRevision, out.CanaryStep, out.Reason); err != nil {
		return printErr("Could not write canary result", err)
	}
	if out.Deadline != nil {
		if _, err := fmt.Fprintf(osStdout, "Deadline: %s · timeout action: %s\n", out.Deadline.UTC().Format("2006-01-02T15:04:05Z"), out.OnTimeout); err != nil {
			return printErr("Could not write canary result", err)
		}
	}
	if out.Signal != nil && out.Signal.Gate != nil {
		for _, r := range out.Signal.Gate.Streaks {
			if _, err := fmt.Fprintf(osStdout, "%s: %s (%d consecutive windows)\n", r.Route, r.Status, r.Count); err != nil {
				return printErr("Could not write canary result", err)
			}
		}
	}
	return 0
}

func cmdCanaryAdvance(args []string) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return printErr("Usage", fmt.Errorf("gregale release canary advance DEPLOYMENT_ID --expected-step N [--profile-policy-revision REV --profile-override-reason TEXT]"))
	}
	fs := newFlagSet("canary advance", flag.ContinueOnError)
	step := fs.Int("expected-step", -1, "observed stage to advance")
	revision := fs.Int64("profile-policy-revision", -1, "current profile policy revision for an explicit override")
	reason := fs.String("profile-override-reason", "", "audited reason for overriding only the profiling gate")
	if err := fs.Parse(args[1:]); err != nil {
		return 1
	}
	if code, ok := appSlugForDeploymentID("canary advance", args[0]); ok {
		return code
	}
	if fs.NArg() != 0 || *step < 0 || (*revision >= 0) != (strings.TrimSpace(*reason) != "") || len(*reason) > api.ProfileGateOverrideMaxReasonBytes {
		return printErr("Invalid advance", fmt.Errorf("require --expected-step; an override needs both the current revision and a bounded nonblank reason"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var out api.CanaryAdvanceResponse
	if *revision >= 0 {
		out, err = client.AdvanceCanaryWithProfileOverride(context.Background(), args[0], *step, api.ProfileGateOverride{ExpectedPolicyRevision: *revision, Reason: *reason})
	} else {
		out, err = client.AdvanceCanary(context.Background(), args[0], *step)
	}
	if err != nil {
		return printEventLossError("Could not advance canary", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if _, err := fmt.Fprintf(osStdout, "Canary %s: traffic %d%% · audit %s\n", args[0], out.Deployment.TrafficPercent, out.AuditID); err != nil {
		return printErr("Could not write canary result", err)
	}
	renderTrafficEventLoss(osStdout, out.Deployment.EventLossPromotion)
	return 0
}
