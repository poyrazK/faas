// commands_ai_task_canaries.go — `gregale ai task-canaries`
// (ADR-20261217234800, planning ADR-20261218003000): send a measured share
// of an app's tasks to a second AI route and judge it by how tasks end.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/aitasks"
	"github.com/onebox-faas/faas/pkg/api"
)

const aiTaskCanaryConfigUsage = "--task-type <name> --control <route-id> --candidate <route-id> --min-completion <percent> --min-quality <percent> " +
	"--max-p95-ms <ms> --deadline-minutes <n> --deployment <id> --prompt <prompt-id> --prompt-version <n> --enrollment-minutes <n> --success-rule <name>"

const aiTaskCanariesUsage = "usage: gregale ai task-canaries list --app <slug>\n" +
	"       gregale ai task-canaries plan --app <slug> " + aiTaskCanaryConfigUsage +
	" --eligible-per-day <n> --expected-completion <percent> [--quality-failures <n>] [--control-cost <USD>] [--candidate-cost <USD>]\n" +
	"       gregale ai task-canaries launch --app <slug> " + aiTaskCanaryConfigUsage + " [--comparison <id>] [--ci-run <id> --ci-suite <name> --ci-version <n> (--ci-file <path> | --ci-digest <sha256>)] [--max-pass-loss <points>] [--agent-receipt <receipt>]\n" +
	"       gregale ai task-canaries show <canary-id> --app <slug>\n" +
	"       gregale ai task-canaries promote <canary-id> --app <slug> --revision <n>\n" +
	"       gregale ai task-canaries stop <canary-id> --app <slug>"

// aiTaskCanaryPositionals is how many positional arguments each verb takes.
var aiTaskCanaryPositionals = map[string]int{"list": 0, "plan": 0, "launch": 0, "show": 1, "promote": 1, "stop": 1}

type aiTaskCanaryFlags struct {
	aiTaskConfigFlags
	deployment, prompt, successRule, comparison, maxPassLoss, receipt *string
	promptVersion, enrollment                                         *int
	// launch: the CI run that passed the approved fixture suite
	ciRun, ciSuite, ciDigest, ciFile *string
	ciVersion                        *int
	// plan
	daily, completion, misses  *int
	controlCost, candidateCost *string
	// promote
	revision *int64
}

func addAITaskCanaryFlags(fs *flag.FlagSet) aiTaskCanaryFlags {
	return aiTaskCanaryFlags{
		aiTaskConfigFlags: addAITaskConfigFlags(fs),
		deployment:        fs.String("deployment", "", "the app's live production deployment the canary is pinned to"),
		prompt:            fs.String("prompt", "", "the managed prompt's ID; its live version must call the control route"),
		promptVersion:     fs.Int("prompt-version", 0, "the prompt's live version"),
		enrollment:        fs.Int("enrollment-minutes", 0, "how long new tasks join the canary, 1 to 10080 minutes"),
		successRule:       fs.String("success-rule", "", "a name for the rule your app uses to call a task completed"),
		comparison:        fs.String("comparison", "", "launch: a passed model comparison of the two routes' first targets, as evidence"),
		maxPassLoss:       fs.String("max-pass-loss", "", "launch: most percentage points of quality passes the candidate may lose, 0 to 100"),
		receipt:           fs.String("agent-receipt", "", "launch: the receipt of a passed agent rehearsal, where rehearsals are required"),
		ciRun:             fs.String("ci-run", "", "launch: the numeric ID of the CI run that passed the fixture suite, as evidence"),
		ciSuite:           fs.String("ci-suite", "", "launch: the fixture suite approved with gregale ai dev approve"),
		ciVersion:         fs.Int("ci-version", 0, "launch: the approved suite version"),
		ciFile:            fs.String("ci-file", "", "launch: the suite's fixture file to take the SHA-256 of"),
		ciDigest:          fs.String("ci-digest", "", "launch: the SHA-256 of the suite's fixture file, in hex"),
		daily:             fs.Int("eligible-per-day", 0, "plan: tasks of this type the app starts per day"),
		completion:        fs.Int("expected-completion", 0, "plan: share of tasks you expect to complete, 1 to 100 percent"),
		misses:            fs.Int("quality-failures", 0, "plan: completed candidate tasks you expect to fail their quality check"),
		controlCost:       fs.String("control-cost", "", "plan: average AI cost of one control task in US dollars (default: unknown)"),
		candidateCost:     fs.String("candidate-cost", "", "plan: average AI cost of one candidate task in US dollars (default: unknown)"),
		revision:          fs.Int64("revision", -1, "promote: the canary's revision in the review you are approving"),
	}
}

func (f aiTaskCanaryFlags) config() (aitasks.RolloutConfig, error) {
	config := aitasks.RolloutConfig{Config: f.aiTaskConfigFlags.config(), Deployment: *f.deployment, PromptID: *f.prompt,
		Version: *f.promptVersion, Window: *f.enrollment, Success: *f.successRule, Comparison: *f.comparison}
	if *f.maxPassLoss != "" {
		points, err := strconv.ParseFloat(*f.maxPassLoss, 64)
		if err != nil {
			return config, errors.New("--max-pass-loss is a number of percentage points, 0 to 100")
		}
		config.MaxPassLossPP = &points
	}
	if !config.Valid() {
		return config, errors.New("a task canary needs " + aiTaskCanaryConfigUsage)
	}
	return config, nil
}

// ciEvidence is the CI run a launch cites, nil without --ci flags. Citing it
// is the operator's statement that the run passed; apid checks that the suite
// version is the approved one.
func (f aiTaskCanaryFlags) ciEvidence() (*aitasks.CIEvidence, error) {
	if *f.ciRun == "" && *f.ciSuite == "" && *f.ciVersion == 0 && *f.ciFile == "" && *f.ciDigest == "" {
		return nil, nil
	}
	suite, err := aiFixtureSuite(*f.ciSuite, *f.ciVersion, *f.ciFile, *f.ciDigest)
	if err != nil {
		return nil, fmt.Errorf("CI evidence: %w", err)
	}
	if run, err := strconv.ParseUint(*f.ciRun, 10, 64); err != nil || run == 0 {
		return nil, errors.New("--ci-run is the CI run's numeric ID")
	}
	return &aitasks.CIEvidence{Run: *f.ciRun, Suite: suite.Name, Version: suite.Version, Digest: suite.Digest, Passed: true}, nil
}

func cmdAITaskCanaries(args []string) int {
	if len(args) == 0 {
		return printErr("Invalid ai task-canaries arguments", errors.New(aiTaskCanariesUsage))
	}
	verb := args[0]
	fs := newFlagSet("ai task-canaries "+verb, flag.ContinueOnError)
	slug := fs.String("app", "", "the app whose tasks are measured (required)")
	flags := addAITaskCanaryFlags(fs)
	want, known := aiTaskCanaryPositionals[verb]
	if err := parseInterspersed(fs, args[1:]); err != nil || !known || *slug == "" || fs.NArg() != want {
		return printErr("Invalid ai task-canaries arguments", errors.New(aiTaskCanariesUsage))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	switch verb {
	case "list":
		raw, err := client.ListAITaskRollouts(ctx, *slug)
		return aiPilotOut(raw, err, "Could not list task canaries", printAITaskCanaries)
	case "plan":
		return cmdAITaskCanariesPlan(ctx, client, *slug, flags)
	case "launch":
		return cmdAITaskCanariesLaunch(ctx, client, *slug, flags)
	case "show":
		raw, err := client.ReviewAITaskRollout(ctx, *slug, fs.Arg(0))
		return aiPilotOut(raw, err, "Could not read the task canary", func(review aitasks.Review) { printAITaskCanaryReview(*slug, review) })
	}
	decision := aitasks.Decision{Action: verb}
	if verb == "promote" {
		// The revision ties the approval to the review the operator read.
		if *flags.revision < 0 {
			return printErr("Invalid ai task-canaries arguments", errors.New("promote needs --revision from gregale ai task-canaries show"))
		}
		decision.Revision = *flags.revision
	}
	return cmdAITaskCanariesDecide(ctx, client, *slug, fs.Arg(0), decision)
}

// cmdAITaskCanariesPlan forecasts a canary's sample and spend. It enrolls
// nothing and calls no provider.
func cmdAITaskCanariesPlan(ctx context.Context, client *api.Client, slug string, flags aiTaskCanaryFlags) int {
	config, err := flags.config()
	if err != nil {
		return printErr("Invalid task canary", err)
	}
	request := aitasks.PlanRequest{Config: config, Daily: *flags.daily, Completion: *flags.completion, Misses: *flags.misses}
	for _, cost := range []struct {
		flag, value string
		into        **int64
	}{{"--control-cost", *flags.controlCost, &request.ControlCost}, {"--candidate-cost", *flags.candidateCost, &request.CandidateCost}} {
		if cost.value == "" {
			continue
		}
		millicents, err := parseUSDMillicents(cost.value)
		if err != nil {
			return printErr("Invalid plan", fmt.Errorf("%s: %w", cost.flag, err))
		}
		*cost.into = &millicents
	}
	if !request.Valid() {
		return printErr("Invalid plan", errors.New("--eligible-per-day is 1 to 10000000, --expected-completion 1 to 100, --quality-failures 0 to 100, "+
			"costs at most USD 1000; a plan takes no --comparison"))
	}
	body, err := json.Marshal(request)
	if err != nil {
		return printErr("Could not plan the task canary", err)
	}
	raw, err := client.PlanAITaskRollout(ctx, slug, body)
	return aiPilotOut(raw, err, "Could not plan the task canary", printAITaskCanaryPlan)
}

// cmdAITaskCanariesLaunch starts a canary. The launch is the operator's
// approval to send measured tasks to the candidate route.
func cmdAITaskCanariesLaunch(ctx context.Context, client *api.Client, slug string, flags aiTaskCanaryFlags) int {
	config, err := flags.config()
	if err == nil {
		config.CI, err = flags.ciEvidence()
	}
	if err != nil {
		return printErr("Invalid task canary", err)
	}
	body, err := json.Marshal(struct {
		aitasks.RolloutConfig
		Receipt string `json:"agent_receipt,omitempty"`
	}{config, *flags.receipt})
	if err != nil {
		return printErr("Could not launch the task canary", err)
	}
	raw, err := client.LaunchAITaskRollout(ctx, slug, body)
	return aiPilotOut(raw, err, "Could not launch the task canary", func(canary aitasks.Rollout) {
		printAITaskCanary(canary)
		_, _ = fmt.Fprintf(osStdout, "Review it with: gregale ai task-canaries show %s --app %s\n", canary.ID, slug)
	})
}

func cmdAITaskCanariesDecide(ctx context.Context, client *api.Client, slug, id string, decision aitasks.Decision) int {
	body, err := json.Marshal(decision)
	if err != nil {
		return printErr("Could not "+decision.Action+" the task canary", err)
	}
	raw, err := client.DecideAITaskRollout(ctx, slug, id, body)
	return aiPilotOut(raw, err, "Could not "+decision.Action+" the task canary", printAITaskCanary)
}

func printAITaskCanaries(list struct {
	Items []aitasks.Rollout `json:"items"`
}) {
	if len(list.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "(no task canaries)")
		return
	}
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tSTATE\tPROMPT\tTASK TYPE\tCONTROL\tCANDIDATE\tENROLLMENT CLOSES")
	for _, canary := range list.Items {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", canary.ID, aiTaskCanaryState(canary), canary.Prompt, canary.Config.TaskType,
			canary.Config.Control, canary.Config.Candidate, canary.Close.UTC().Format(time.RFC3339))
	}
	_ = tw.Flush()
}

func aiTaskCanaryState(canary aitasks.Rollout) string {
	if canary.Reason == "" {
		return canary.State
	}
	return canary.State + " (" + canary.Reason + ")"
}

func printAITaskCanary(canary aitasks.Rollout) {
	_, _ = fmt.Fprintf(osStdout, "Task canary %s: %s, revision %d\n  prompt %s v%d, %s tasks, control route %s, candidate route %s\n  enrollment closes %s\n",
		canary.ID, aiTaskCanaryState(canary), canary.Revision, canary.Prompt, canary.Config.Version, canary.Config.TaskType,
		canary.Config.Control, canary.Config.Candidate, canary.Close.UTC().Format(time.RFC3339))
}

func printAITaskCanaryReview(slug string, review aitasks.Review) {
	printAITaskCanary(review.Rollout)
	_, _ = fmt.Fprintf(osStdout, "  %d eligible tasks, %d calls still open, outcomes complete %s\n", review.Eligible, review.OpenCalls,
		review.Matures.UTC().Format(time.RFC3339))
	if lost := review.LostControl + review.LostCandidate; lost > 0 {
		outcome := "left out of the comparison"
		if slices.Contains(review.Report.Recommendation.Reasons, "incomplete_spend") {
			outcome = "their spend is unknown"
		}
		_, _ = fmt.Fprintf(osStdout, "  %d control and %d candidate tasks lost their gateway: %s\n", review.LostControl, review.LostCandidate, outcome)
	}
	printAITaskReport(review.Report)
	for _, target := range review.Targets {
		_, _ = fmt.Fprintf(osStdout, "  %s served by %s %s (position %d): %d calls, %d failed, %s\n", target.Arm, target.Integration, target.Model,
			target.Position, target.Calls, target.Failures, financialMoney(target.Spend))
	}
	if review.Rollout.State == "running" && review.Report.Recommendation.Action == "suggest_candidate" {
		_, _ = fmt.Fprintf(osStdout, "Approve the candidate with: gregale ai task-canaries promote %s --app %s --revision %d\n",
			review.Rollout.ID, slug, review.Rollout.Revision)
	}
}

func printAITaskCanaryPlan(plan aitasks.Plan) {
	_, _ = fmt.Fprintf(osStdout, "Plan: %s\n  %d eligible tasks", plan.Status, plan.Eligible)
	if plan.Capped {
		_, _ = fmt.Fprint(osStdout, " (at the enrollment cap)")
	}
	_, _ = fmt.Fprintf(osStdout, ", %d assigned and %d completed per arm; review after %d minutes\n", plan.Assignments, plan.Completed, plan.ReviewMinutes)
	if plan.QualityMinimum != nil {
		_, _ = fmt.Fprintf(osStdout, "  the candidate needs %d completed tasks to prove its quality\n", *plan.QualityMinimum)
	}
	if plan.MinimumMinutes != nil {
		_, _ = fmt.Fprintf(osStdout, "  shortest enrollment that reaches the sample: %d minutes\n", *plan.MinimumMinutes)
	}
	spend := func(label string, millicents *int64) {
		if millicents != nil {
			_, _ = fmt.Fprintf(osStdout, "  expected %s spend %s\n", label, financialMoney(*millicents))
		}
	}
	spend("control", plan.ControlSpend)
	spend("candidate", plan.CandidateSpend)
}
