package postgresrehearsal

import (
	"path"
	"strconv"
	"strings"
	"unicode"

	"github.com/onebox-faas/faas/pkg/api"
)

const ConcurrentIndexSuggestionCode = "review_concurrent_index"

type MigrationFixSuggestion struct {
	Code          string                 `json:"code"`
	FindingCode   string                 `json:"finding_code"`
	Path          string                 `json:"path"`
	Line          int                    `json:"line,omitempty"`
	Workload      string                 `json:"workload,omitempty"`
	Prerequisites []string               `json:"prerequisites"`
	PreviewArgs   []string               `json:"preview_args"`
	VerifyArgs    []string               `json:"verify_args"`
	Stages        []MigrationPlanStage   `json:"stages,omitempty"`
	Blockers      []MigrationPlanBlocker `json:"blockers,omitempty"`
}

// MigrationFixSuggestions offers exact-pair handoffs for an index lock
// timeout or a column type advisory. Local suggest checks the SQL shape.
func MigrationFixSuggestions(pr api.PostgresMigrationPullRequest, expectedBase, expectedHead string) []MigrationFixSuggestion {
	if !canReplayPullRequestTraffic(pr, expectedBase, expectedHead) || pr.LockRisks == nil {
		return nil
	}
	run, root := pr.Run, pr.AppRoot
	observed := make(map[string]string)
	add := func(budget *api.PostgresMigrationTrafficBudget, workload string) {
		if budget != nil && budget.Code == api.PostgresMigrationTrafficLockTimeout && budget.Status == "failed" {
			if _, exists := observed[budget.Path]; !exists {
				observed[budget.Path] = workload
			}
		}
	}
	if pr.TrafficBudget != nil {
		add(pr.TrafficBudget, pr.TrafficBudget.Workload)
	}
	if pr.TrafficCoverage != nil {
		for _, file := range pr.TrafficCoverage.Files {
			add(file.Budget, "")
		}
	}
	for _, workload := range pr.TrafficWorkloads {
		add(workload.Budget, workload.Name)
		if workload.TrafficCoverage != nil {
			for _, file := range workload.TrafficCoverage.Files {
				add(file.Budget, workload.Name)
			}
		}
	}
	var suggestions []MigrationFixSuggestion
	seen := make(map[string]bool)
	for _, risk := range *pr.LockRisks {
		key := risk.Code + "/" + risk.Path
		if seen[key] || !api.ValidPostgresMigrationLockRiskPath(risk.Path) || path.Dir(risk.Path) != path.Join(root, "migrations") {
			continue
		}
		hint := MigrationFixSuggestion{FindingCode: risk.Code, Path: risk.Path, Line: risk.Line}
		switch risk.Code {
		case api.PostgresMigrationIndexBuildBlocksWrites:
			workload, measured := observed[risk.Path]
			if !measured {
				continue
			}
			hint.Code, hint.Workload = ConcurrentIndexSuggestionCode, workload
			hint.Prerequisites = []string{"nontransactional_runner", "ordinary_nonpartitioned_table", "base_traffic_workload"}
		case api.PostgresMigrationColumnTypeMayRewrite:
			hint.Code = StagedColumnChangeSuggestionCode
			hint.Prerequisites = []string{"nullable_nonkey_integer_column", "single_column_primary_key", "base_traffic_workload"}
			hint.Stages = StagedColumnChangeStages()
			hint.Blockers = []MigrationPlanBlocker{{
				Code:       "column_widening_local_review_required",
				NextAction: "Run the preview against the pinned commits to check the statement and committed table definition.",
			}}
		default:
			continue
		}
		seen[key] = true
		hint.PreviewArgs = []string{"postgres", "migration", "suggest", "--root", root, "--base-ref", pr.BaseSHA,
			"--head-ref", pr.HeadSHA, "--file", risk.Path, "--json"}
		if hint.Workload != "" {
			hint.PreviewArgs = append(hint.PreviewArgs, "--workload", hint.Workload)
		}
		hint.VerifyArgs = append(append([]string{}, hint.PreviewArgs...), "--verify", "--major", strconv.Itoa(int(run.TestedPostgresMajor)))
		suggestions = append(suggestions, hint)
	}
	return suggestions
}

// AttachTrafficWorkloadReplayArgs supplies an argument array only once
// the exact commit pair and database version are verified.
func AttachTrafficWorkloadReplayArgs(pr *api.PostgresMigrationPullRequest) {
	if !canReplayPullRequestTraffic(*pr, "", "") {
		return
	}
	for i := range pr.TrafficWorkloads {
		item := &pr.TrafficWorkloads[i]
		if item.Budget == nil || item.Budget.Status != "failed" || !api.ValidPostgresMigrationWorkloadName(item.Name) ||
			!api.ValidPostgresMigrationLockRiskPath(item.Budget.Path) {
			continue
		}
		switch item.Budget.Code {
		case api.PostgresMigrationTrafficLockTimeout, api.PostgresMigrationTrafficLatencyExceeded:
			item.ReplayArgs = []string{"postgres", "migration", "replay", "--root", pr.AppRoot,
				"--base-ref", pr.BaseSHA, "--head-ref", pr.HeadSHA, "--major", strconv.Itoa(int(pr.Run.TestedPostgresMajor)),
				"--json", "--require-traffic-pass", "--workload", item.Name}
		}
	}
}

func canReplayPullRequestTraffic(pr api.PostgresMigrationPullRequest, expectedBase, expectedHead string) bool {
	run, root := pr.Run, pr.AppRoot
	return ValidExpectedPair(pr.BaseSHA, pr.HeadSHA) && pr.Matches(pr.App, pr.PR, expectedBase, expectedHead) &&
		pr.Status == "passed" && run != nil && run.Status == "passed" && run.TestedPostgresMajor >= 15 && run.TestedPostgresMajor <= 18 &&
		root != "" && len(root) <= 1024 && !path.IsAbs(root) && path.Clean(root) == root &&
		root != ".." && !strings.HasPrefix(root, "../") && !strings.ContainsRune(root, '\\') &&
		strings.IndexFunc(root, func(r rune) bool { return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' }) < 0
}
