package main

// `gregale agent rule check` (dispatched as `agents rules-check`;
// ADR-20261228090000 §6): what the tool rules and limits of gregale.yaml say
// about one call, or about the calls that past runs recorded.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/big"
	"os"
	"text/tabwriter"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentRuleCheckUsage   = "usage: gregale agent rule check <agent> (--tool TOOL --args JSON [--tainted] | --run RUN | --runs N) [--path DIR] [--json]"
	agentRuleCheckRunsMax = 50
)

// checkedCall is what the file's rules say about one call.
type checkedCall struct {
	Run  string `json:"run,omitempty"`
	Seq  int64  `json:"seq,omitempty"`
	Tool string `json:"tool"`
	// Result is allow, approve, deny, or unknown for a call whose arguments
	// were not recorded in full.
	Result string `json:"result"`
	Reason string `json:"reason,omitempty"`
	Detail string `json:"detail,omitempty"`
}

type ruleCheckReport struct {
	Agent string        `json:"agent"`
	Runs  int           `json:"runs"`
	Calls []checkedCall `json:"calls"`
}

const ruleResultUnknown = "unknown"

func cmdAgentRuleCheck(args []string) int {
	fs := newFlagSet("agents rules-check", flag.ContinueOnError)
	dir := fs.String("path", ".", "directory with gregale.yaml")
	tool := fs.String("tool", "", "tool of the call to check")
	raw := fs.String("args", "{}", "the call's arguments, as JSON")
	tainted := fs.Bool("tainted", false, "the run has read outside content")
	run := fs.String("run", "", "check the calls this run recorded")
	runs := fs.Int("runs", 0, "check the calls of the agent's newest N runs")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	chosen := 0
	for _, set := range []bool{*tool != "", *run != "", *runs != 0} {
		if set {
			chosen++
		}
	}
	if fs.NArg() != 1 || chosen != 1 || *runs < 0 || *runs > agentRuleCheckRunsMax {
		PrintUsage(os.Stderr, agentRuleCheckUsage, "agents")
		return 1
	}
	policy, err := localAgentPolicy(*dir, fs.Arg(0))
	if err != nil {
		return printErr("Could not read the agent's rules", err)
	}
	report := ruleCheckReport{Agent: fs.Arg(0)}
	if *tool != "" {
		if !json.Valid([]byte(*raw)) {
			return printErr("Invalid --args", errors.New("it must be a JSON object, such as '{\"amount\": 50}'"))
		}
		checker := ruleChecker{policy: policy, tainted: *tainted}
		report.Calls = []checkedCall{checker.check(*tool, json.RawMessage(*raw))}
	} else if err := report.pastRuns(context.Background(), policy, *run, *runs); err != nil {
		return printErr("Could not check past runs", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(report))
	}
	report.print(*tool != "")
	return 0
}

// localAgentPolicy is the policy that gregale.yaml declares for the agent.
func localAgentPolicy(dir, name string) (*api.AgentCapabilityPolicy, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open source directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	manifest, err := readCustomerOperationManifest(root)
	if err != nil {
		return nil, err
	}
	// Plan limits are the deploy's to check.
	if err := manifest.ValidateForPlan(api.PlanScale); err != nil {
		return nil, err
	}
	for i := range manifest.Agents {
		if manifest.Agents[i].Name == name {
			return manifest.Agents[i].ToolPolicy(), nil
		}
	}
	return nil, fmt.Errorf("gregale.yaml declares no agent named %q", name)
}

// ruleChecker follows one run: its limits count the calls that would run,
// taking every approval as given.
type ruleChecker struct {
	policy  *api.AgentCapabilityPolicy
	tainted bool
	calls   map[string]int
	total   map[string]*big.Rat
	// partial: a call of the tool had no recorded arguments, so its total is
	// at least what total says.
	partial map[string]bool
}

// count adds a call to its tool's use. amount is empty when it is not known.
func (c *ruleChecker) count(tool, amount string) {
	if c.calls == nil {
		c.calls, c.total, c.partial = map[string]int{}, map[string]*big.Rat{}, map[string]bool{}
	}
	if c.total[tool] == nil {
		c.total[tool] = new(big.Rat)
	}
	c.calls[tool]++
	if v, ok := new(big.Rat).SetString(amount); ok {
		c.total[tool].Add(c.total[tool], v)
	} else {
		c.partial[tool] = true
	}
}

// used is the tool's calls and total so far.
func (c *ruleChecker) used(tool string) (int, string) {
	if c.total[tool] == nil {
		return 0, "0"
	}
	return c.calls[tool], c.total[tool].RatString()
}

func (c *ruleChecker) check(tool string, args json.RawMessage) checkedCall {
	d := agenttools.DecideCall(c.policy, tool, args, c.tainted)
	unsure := false
	if limit, ok := c.policy.ToolLimit(tool); ok && !agenttools.Closes(tool, args) {
		amount, readable := agenttools.LimitAmount(limit, args)
		calls, total := c.used(tool)
		over := agenttools.OverLimit(limit, calls, total, amount)
		d = agenttools.ApplyLimit(c.policy, limit, d, over, readable)
		if d.Mode != api.AgentCapabilityDeny {
			unsure = !over && limit.Sum != nil && c.partial[tool]
			c.count(tool, amount)
		}
	}
	if d.Mode != api.AgentCapabilityDeny && agenttools.Taints(c.policy, tool, args) {
		c.tainted = true
	}
	out := checkedCall{Tool: tool, Result: d.Mode, Reason: d.Reason, Detail: d.Detail}
	if unsure {
		out = checkedCall{Tool: tool, Result: ruleResultUnknown, Detail: "an earlier call's arguments were not recorded, so the total is not known"}
	}
	if !c.policy.Lists(tool) {
		out.Detail = "the policy does not offer this tool"
	}
	return out
}

func (r *ruleCheckReport) pastRuns(ctx context.Context, policy *api.AgentCapabilityPolicy, run string, newest int) error {
	client, err := authedClient()
	if err != nil {
		return err
	}
	ids := []string{run}
	if newest > 0 {
		page, err := client.QueryAgentRuns(ctx, api.AgentRunQuery{Agent: r.Agent, Limit: newest})
		if err != nil {
			return err
		}
		ids = ids[:0]
		for _, item := range page.Items {
			ids = append(ids, item.ID)
		}
	}
	for _, id := range ids {
		if err := r.pastRun(ctx, client, policy, id); err != nil {
			return fmt.Errorf("run %s: %w", id, err)
		}
	}
	r.Runs = len(ids)
	return nil
}

func (r *ruleCheckReport) pastRun(ctx context.Context, client *Client, policy *api.AgentCapabilityPolicy, id string) error {
	run, err := client.GetAgentRun(ctx, id)
	if err != nil {
		return err
	}
	checker := ruleChecker{policy: policy, tainted: run.InputUntrusted || run.GitHub != nil}
	for after := int64(0); ; {
		page, err := client.ListAgentRunEvents(ctx, id, after)
		if err != nil {
			return err
		}
		for _, event := range page.Items {
			switch event.Type {
			case api.AgentRunEventTainted:
				checker.tainted = true
			case api.AgentRunEventToolStarted:
				call, err := checkRecordedCall(ctx, client, &checker, id, event)
				if err != nil {
					return err
				}
				r.Calls = append(r.Calls, call)
			}
		}
		if page.Finished || len(page.Items) == 0 || page.NextAfter <= after {
			return nil
		}
		after = page.NextAfter
	}
}

func checkRecordedCall(ctx context.Context, client *Client, checker *ruleChecker, run string, event api.AgentRunEvent) (checkedCall, error) {
	var data struct {
		Tool string `json:"tool"`
	}
	if err := json.Unmarshal(event.Data, &data); err != nil {
		return checkedCall{}, fmt.Errorf("read event %d: %w", event.Seq, err)
	}
	call := checkedCall{Tool: data.Tool, Result: ruleResultUnknown, Detail: "its arguments were not recorded"}
	if event.HasContent {
		content, err := client.GetAgentRunEventContent(ctx, run, event.Seq)
		if err != nil {
			return call, err
		}
		if content.Input != nil && !content.InputTruncated {
			call = checker.check(data.Tool, json.RawMessage(*content.Input))
			call.Run, call.Seq = run, event.Seq
			return call, nil
		}
	}
	checker.count(data.Tool, "")
	call.Run, call.Seq = run, event.Seq
	return call, nil
}

func (r ruleCheckReport) print(one bool) {
	words := map[string]string{api.AgentCapabilityAllow: "runs alone", api.AgentCapabilityApprove: "waits for approval",
		api.AgentCapabilityDeny: "refused", ruleResultUnknown: "unknown"}
	if one {
		_, _ = fmt.Fprintf(osStdout, "%s: %s", terminalSafe(r.Calls[0].Tool), words[r.Calls[0].Result])
		if d := r.Calls[0].Detail; d != "" {
			_, _ = fmt.Fprintf(osStdout, " (%s)", terminalSafe(d))
		}
		_, _ = fmt.Fprintln(osStdout)
		return
	}
	count := map[string]int{}
	for _, c := range r.Calls {
		count[c.Result]++
	}
	_, _ = fmt.Fprintf(osStdout, "%d recorded calls of %d runs: %d run alone, %d wait for approval, %d refused, %d that the recording cannot tell.\n", len(r.Calls), r.Runs,
		count[api.AgentCapabilityAllow], count[api.AgentCapabilityApprove], count[api.AgentCapabilityDeny], count[ruleResultUnknown])
	if count[api.AgentCapabilityApprove]+count[api.AgentCapabilityDeny] == 0 {
		return
	}
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "\nRUN\tEVENT\tTOOL\tRESULT\tWHY")
	for _, c := range r.Calls {
		if c.Result != api.AgentCapabilityApprove && c.Result != api.AgentCapabilityDeny {
			continue
		}
		why := c.Detail
		if why == "" {
			why = c.Reason
		}
		_, _ = fmt.Fprintf(tw, "%s\t%d\t%s\t%s\t%s\n", terminalSafe(c.Run), c.Seq, terminalSafe(terminalSafeLine(c.Tool, 60)), words[c.Result], terminalSafe(why))
	}
	_ = tw.Flush()
}
