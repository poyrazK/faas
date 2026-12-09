// commands_rollouts.go — `gregale rollouts recover <slug>` (SAFE-RELEASES-R,
// issue #976 / ADR-122). The operator manual-recovery escape hatch.
//
// Pattern mirrors commands_alerts.go: a small dispatcher with one
// subcommand, FlagSet parsing for the closed-set action + the
// optional reason, an authedClient round-trip via
// Client.RecoverRollout (pkg/api/client.go), and a friendly echo
// of the post-recovery deployment + audit row id.
//
// Closed-set discipline: --action ∈ {"advance", "promote", "abort"}
// is validated AGAINST api.AllowedRecoverRolloutAction BEFORE the
// network round-trip so a CLI typo costs zero latency and the
// server's 422 ErrInvalidRecoverAction is unreachable from the CLI.
// The store re-validates the same closed-set as defence-in-depth.

package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	rolloutsUsage        = rolloutsRecoverUsage + "\n" + rolloutsStatusUsage + "\n" + rolloutsHistoryUsage
	rolloutsRecoverUsage = "usage: gregale rollouts recover <slug> --action advance|promote|abort [--expected-step N] [--deployment ID|vN --expected-predecessor ID|vN] [--reason <text>]\n       gregale rollouts recover <slug> --action abort --from-comparison COMPARISON_ID [--reason TEXT] [--yes] [--wait] [--json]\n       gregale rollouts recover <slug> --action advance --from-comparison COMPARISON_ID [--expected-step N] [--reason TEXT] [--yes] [--json]\n       gregale rollouts recover <slug> --action advance|abort --from-preview-comparison URL [--expected-step N] [--yes]"
)

func cmdRollouts(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, rolloutsUsage, "rollouts")
		return 1
	}
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		PrintUsage(osStdout, rolloutsUsage, "rollouts")
		return 0
	}
	switch args[0] {
	case "recover":
		return cmdRolloutsRecover(args[1:])
	case "status":
		return cmdRolloutsStatus(args[1:])
	case "history":
		return cmdRolloutsHistory(args[1:])
	}
	printCommandValidation(os.Stderr, "unknown rollouts subcommand %q\n", args[0])
	return unknownSubcommandChoices(os.Stderr, "rollouts", nestedCliCommand("rollouts"), args[0])
}

// cmdRolloutsRecover is the canonical manual-recovery path.
//
// Usage:
//
//	gregale rollouts recover <slug> --action advance|promote|abort [--reason <text>]
//
// Where:
//
//   - <slug> is the app's slug (positional; required).
//   - --action advance moves the canary to the next stage of its
//     own ladder (preset or custom stages), and completes it at
//     100% when that is the last stage. It requires the
//     rollout to be stuck (canary_step_started_at older than 30
//     minutes — the canned stuck-after window in
//     pkg/safedeploy.StuckAfterDuration). The CLI surfaces the
//     server's 409 ErrRolloutNotStuck with the suggestion "use
//     --action promote instead" if the operator typos this on a
//     healthy rollout.
//   - --action promote short-circuits the rollout to 100% /
//     rollout_state='complete'. No stuck-check; this is the
//     operator's "I'm sure, ship it" path.
//   - --action abort flips rollout_state='aborted' with the
//     supplied reason. Emits a deploy.rolled_back audit row.
//   - --reason is optional but recommended; the value lands in
//     the deployment_audit row's data payload so SOC 2 / GDPR
//     auditors can re-derive the operator's intent.
//
// Returns 0 on success, 1 on usage error, prints the
// post-recovery deployment + audit id on stdout (or the JSON
// shape via --json).
func cmdRolloutsRecover(args []string) int {
	if hasHelpFlag(args) {
		PrintUsage(osStdout, rolloutsRecoverUsage, "rollouts")
		return 0
	}
	fs := newFlagSet("rollouts recover", flag.ContinueOnError)
	action := fs.String("action", "", "recover action (advance|promote|abort)")
	reason := fs.String("reason", "", "operator-supplied reason (logged to deployment_audit)")
	deployment := fs.String("deployment", "", "exact deployment ID or vN (abort only)")
	predecessor := fs.String("expected-predecessor", "", "exact retained predecessor ID or vN (requires --deployment)")
	comparison := fs.String("from-comparison", "", "comparison UUID of an active balanced canary")
	previewComparison := fs.String("from-preview-comparison", "", "saved preview comparison URL of a balanced canary")
	yes := fs.Bool("yes", false, "confirm the reviewed comparison canary action")
	wait := fs.Bool("wait", false, "wait for the restored release to answer the original comparison GET")
	expectedStep := fs.Int("expected-step", -1, "observed canary step; refuse if the canary has moved (advance and promote)")
	// The public usage is `recover <slug> --action ...`, while the
	// standard flag package stops parsing at the first positional
	// argument. Peel off the documented slug first so both that
	// spelling and the conventional flags-before-positionals form
	// remain accepted.
	var slug string
	flagArgs := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		slug = args[0]
		flagArgs = args[1:]
	}
	if err := fs.Parse(flagArgs); err != nil {
		return 1
	}
	if slug != "" {
		if rejectUnexpectedFlagArgs(fs) {
			return 1
		}
	} else {
		if fs.NArg() != 1 {
			PrintUsage(os.Stderr, rolloutsRecoverUsage, "rollouts")
			return 1
		}
		slug = fs.Arg(0)
	}
	if slug == "" {
		PrintUsage(os.Stderr, rolloutsRecoverUsage, "rollouts")
		return 1
	}
	if *action == "" {
		return printErr("Missing --action", fmt.Errorf("--action is required (one of: advance, promote, abort)"))
	}
	// Closed-set check BEFORE the network round-trip. The
	// server's 422 ErrInvalidRecoverAction is unreachable from
	// the CLI; the server still re-validates as defence-in-
	// depth so a programmatic caller bypassing the CLI gets
	// the same stable shape.
	if !api.AllowedRecoverRolloutAction(*action) {
		return printErr("Invalid --action", fmt.Errorf("--action must be one of: advance, promote, abort; got %q", *action))
	}
	pinned := *deployment != "" || *predecessor != ""
	comparisonSelected, previewSelected := false, false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "from-comparison":
			comparisonSelected = true
		case "from-preview-comparison":
			previewSelected = true
		}
	})
	if previewSelected {
		_, _, linkErr := api.ParsePreviewRouteComparisonURL(*previewComparison)
		if linkErr != nil || comparisonSelected || pinned || (*action != "abort" && *action != "advance") ||
			*action == "advance" && (*wait || *yes && *expectedStep < 0) || *action == "abort" && *expectedStep >= 0 {
			return printErr("Invalid saved preview rollout selection", fmt.Errorf("use an exact comparison URL and a reviewed stage for advancement"))
		}
		comparisonSelected = true
	}
	if comparisonSelected && !previewSelected && ((*action != "abort" && *action != "advance") || pinned || !api.ValidProductionReplayComparisonID(*comparison)) {
		return printErr("Invalid comparison recovery", fmt.Errorf("--from-comparison requires an exact comparison UUID and action abort or advance"))
	}
	if comparisonSelected && *action == "advance" && (*wait || *yes && *expectedStep < 0) {
		return printErr("Invalid comparison advance", fmt.Errorf("advancement requires --expected-step with --yes. Use comparison status to follow it"))
	}
	if !comparisonSelected && (*yes || *wait) {
		return printErr("Invalid recovery selection", fmt.Errorf("--yes and --wait apply to --from-comparison"))
	}
	if *expectedStep >= 0 && (*action == "abort" || pinned) {
		return printErr("Invalid recovery selection", fmt.Errorf("--expected-step applies only to --action advance or promote"))
	}
	if pinned && (*action != "abort" || *deployment == "" || *predecessor == "") {
		return printErr("Invalid recovery selection", fmt.Errorf("exact recovery requires --action abort, --deployment and --expected-predecessor"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if comparisonSelected {
		if previewSelected {
			return runSavedPreviewRolloutControl(signalCtx, client, slug, *previewComparison, *action, *reason, *expectedStep, *yes, *wait)
		}
		if *action == "advance" {
			return runComparisonCanaryAdvance(signalCtx, client, slug, *comparison, *reason, *expectedStep, *yes)
		}
		return runComparisonCanaryAbort(signalCtx, client, slug, *comparison, *reason, *yes, *wait)
	}
	ctx, cancel := context.WithTimeout(signalCtx, 30*time.Second)
	defer cancel()
	var resp api.RolloutTransitionResponse
	if pinned {
		*deployment, err = resolveBindingDeployment(ctx, client, slug, *deployment)
		if err != nil {
			return printErr("Resolve deployment failed", err)
		}
		*predecessor, err = resolveBindingDeployment(ctx, client, slug, *predecessor)
		if err != nil {
			return printErr("Resolve predecessor failed", err)
		}
		if sameBindingDeployment(*deployment, *predecessor) {
			return printErr("Invalid recovery selection", fmt.Errorf("the predecessor must be different from the candidate deployment"))
		}
		resp, err = client.RecoverExactRollout(ctx, slug, *deployment, *predecessor, *reason)
	} else if *expectedStep >= 0 {
		resp, err = client.RecoverRolloutAtStep(ctx, slug, *action, *reason, *expectedStep)
	} else {
		resp, err = client.RecoverRollout(ctx, slug, *action, *reason)
	}
	if err != nil {
		if signalCtx.Err() != nil {
			return 130
		}
		return printErr("Recover failed", err)
	}
	if pinned && resp.ServiceRecovery != nil {
		h := resp.Deployment.ServiceRolloutHandoff
		receipt := resp.ServiceRecovery
		if resp.Recovery != nil || resp.Deployment.CanaryTotalSteps != 0 || !sameBindingDeployment(resp.Deployment.ID, *deployment) || resp.AuditID == "" || resp.Deployment.RolloutState != "rolling_out" || h == nil || h.Action != "abort" || h.Phase != "pending" || h.BindingsCheck == nil || receipt.Status != "accepted" || receipt.RequestID == "" || h.BindingsCheck.RequestID != receipt.RequestID || h.BindingsCheck.Action != "abort" || h.BindingsCheck.Status != "pending" && h.BindingsCheck.Status != "blocked" || !sameBindingDeployment(h.BindingsCheck.DeploymentID, *predecessor) || !sameBindingDeployment(h.PredecessorDeploymentID, *predecessor) || !sameBindingDeployment(receipt.DeploymentID, *deployment) || !sameBindingDeployment(receipt.PredecessorDeploymentID, *predecessor) {
			return printErr("Invalid recovery receipt", fmt.Errorf("server did not confirm the exact service abort request"))
		}
	} else if pinned && (!sameBindingDeployment(resp.Deployment.ID, *deployment) || resp.Deployment.RolloutState != "aborted" || resp.Deployment.TrafficPercent != 0 || resp.AuditID == "" || resp.Recovery == nil || !sameBindingDeployment(resp.Recovery.DeploymentID, *deployment) || !sameBindingDeployment(resp.Recovery.PredecessorDeploymentID, *predecessor) || resp.Recovery.RestoredTrafficPercent != 100) {
		return printErr("Invalid recovery receipt", fmt.Errorf("server did not confirm the exact canary abort and predecessor restoration"))
	}
	if pinned && resp.Recovery != nil {
		for _, report := range resp.Recovery.BindingsChecks {
			if !report.Passed || report.AllowUnsupported || !sameBindingDeployment(report.DeploymentID, *predecessor) {
				return printErr("Invalid recovery receipt", fmt.Errorf("server returned a failed or mismatched predecessor binding check"))
			}
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	// Human-mode echo: deployment id, post-state, traffic
	// percent, and the audit row id (the operator can paste
	// the audit id into the dashboard's deployment timeline).
	if resp.ServiceRecovery != nil {
		_, _ = fmt.Fprintf(osStdout, "Service abort accepted on app %s; binding checks, routing and drain completion are pending.\n", slug)
	} else {
		_, _ = fmt.Fprintf(osStdout, "Rollout %s on app %s.\n", *action, slug)
	}
	_, _ = fmt.Fprintf(osStdout, "  deployment:  %s\n", resp.Deployment.ID)
	if resp.Deployment.RolloutState != "" {
		_, _ = fmt.Fprintf(osStdout, "  state:       %s\n", resp.Deployment.RolloutState)
	}
	if resp.Deployment.CanaryTotalSteps > 0 {
		_, _ = fmt.Fprintf(osStdout, "  canary_step: %d / %d\n", resp.Deployment.CanaryStep, resp.Deployment.CanaryTotalSteps)
	}
	if handoff := resp.Deployment.ServiceRolloutHandoff; handoff != nil {
		_, _ = fmt.Fprintf(osStdout, "  handoff:     %s / %s\n", handoff.Action, handoff.Phase)
		_, _ = fmt.Fprintf(osStdout, "  retries:     %d\n", handoff.RetryCount)
		if handoff.Generation != 0 {
			_, _ = fmt.Fprintf(osStdout, "  generation:  %d\n", handoff.Generation)
		}
		if len(handoff.MissingGateways) > 0 {
			_, _ = fmt.Fprintf(osStdout, "  missing:     %s\n", strings.Join(handoff.MissingGateways, ", "))
		}
		if handoff.LastError != "" {
			_, _ = fmt.Fprintf(osStdout, "  last_error:  %s\n", handoff.LastError)
		}
	}
	_, _ = fmt.Fprintf(osStdout, "  audit_id:    %s\n", resp.AuditID)
	if resp.Recovery != nil {
		_, _ = fmt.Fprintf(osStdout, "  restored:    %s (%d%% traffic)\n", resp.Recovery.PredecessorDeploymentID, resp.Recovery.RestoredTrafficPercent)
	}
	return 0
}
