package githubd

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"

	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var postgresMigrationCheckCode = regexp.MustCompile("^[a-z0-9_]{0,64}$")
var postgresMigrationRootHash = regexp.MustCompile("^[0-9a-f]{64}$")

func (s *RecoveryService) WritePostgresMigrationCheck(ctx context.Context, req *githubdpb.WritePostgresMigrationCheckRequest) error {
	service, ok := s.Service.(githubdgrpc.PostgresMigrationCheckService)
	if !ok {
		return status.Error(codes.Unimplemented, "githubd: PostgreSQL migration checks are not configured")
	}
	return service.WritePostgresMigrationCheck(ctx, req)
}

func (s *RealService) WritePostgresMigrationCheck(ctx context.Context, req *githubdpb.WritePostgresMigrationCheckRequest) error {
	payload, err := postgresMigrationCheckPayload(req)
	if err != nil {
		return err
	}
	pr, err := s.GetCIPullRequest(ctx, req.AccountId, req.InstallationId, req.RepoFullName, req.PrNumber)
	if err != nil {
		return err
	}
	if pr.HeadSHA != req.HeadSha || pr.BaseBranch != req.BaseBranch ||
		pr.BaseRepositoryID != req.RepoId || pr.HeadRepositoryID != req.RepoId ||
		!strings.EqualFold(pr.BaseRepository, req.RepoFullName) || !strings.EqualFold(pr.HeadRepository, req.RepoFullName) ||
		(pr.State != "open" || pr.Draft) && req.Status != "inactive" {
		return postgresMigrationCheckStale()
	}
	c := s.Checks
	if c == nil || c.Tokens == nil || c.HTTP == nil || c.AppID <= 0 {
		return ci.ErrGitHubUnavailable
	}
	token, err := c.Tokens.Token(ctx, req.InstallationId)
	if err != nil {
		return ci.ErrGitHubUnavailable
	}
	var id int64
	if req.AppRootSha256 == "" {
		id, err = c.findRepositoryCheck(ctx, token, req.RepoFullName, req.HeadSha, payload.Name, payload.ExternalID, c.AppID)
	} else {
		var latest string
		id, latest, err = c.latestPostgresMigrationCheck(ctx, token, req, payload.Name)
		if latest != payload.ExternalID {
			// The latest run names different evidence. Create a fresh
			// run so its annotations describe only the verified pair.
			id = 0
		}
		if id != 0 {
			// GitHub appends annotations on updates. Creating them with
			// the run makes status changes and ordinary retries idempotent.
			payload.Output.Annotations = nil
		}
	}
	if err != nil {
		return err
	}
	if req.Status != "inactive" {
		base, found, err := s.GetBranchHead(ctx, req.AccountId, req.InstallationId, req.RepoFullName, pr.BaseBranch)
		if err != nil || !found {
			return ci.ErrGitHubUnavailable
		}
		if base != req.BaseSha {
			return postgresMigrationCheckStale()
		}
	}
	_, err = c.writeCICheckPayload(ctx, token, req.RepoFullName, id, payload)
	return err
}

func postgresMigrationExternalID(req *githubdpb.WritePostgresMigrationCheckRequest) string {
	return fmt.Sprintf("postgres-migration/%s/%d/%s", req.BindingId, req.PrNumber, req.HeadSha)
}

func (c *ChecksAPI) latestPostgresMigrationCheck(ctx context.Context, token string, req *githubdpb.WritePostgresMigrationCheckRequest, name string) (int64, string, error) {
	prefix := postgresMigrationExternalID(req)
	for page := 1; page <= api.CIGitHubCheckMaxPages; page++ {
		values := url.Values{"filter": {"latest"}, "check_name": {name}, "app_id": {strconv.FormatInt(c.AppID, 10)},
			"per_page": {strconv.Itoa(api.CIGitHubCheckPageSize)}, "page": {strconv.Itoa(page)}}
		endpoint := GitHubAPI + "/repos/" + req.RepoFullName + "/commits/" + req.HeadSha + "/check-runs?" + values.Encode()
		out, err := c.listCICheckPage(ctx, token, endpoint)
		if err != nil {
			return 0, "", err
		}
		for _, run := range out.CheckRuns {
			if run.ID > 0 && run.Name == name && run.HeadSHA == req.HeadSha && run.App.ID == c.AppID &&
				(run.ExternalID == prefix || strings.HasPrefix(run.ExternalID, prefix+"/")) {
				return run.ID, run.ExternalID, nil
			}
		}
		if len(out.CheckRuns) < api.CIGitHubCheckPageSize {
			if out.TotalCount > page*api.CIGitHubCheckPageSize {
				return 0, "", ci.ErrGitHubUnavailable
			}
			return 0, "", nil
		}
	}
	return 0, "", ci.ErrGitHubUnavailable
}

func postgresMigrationCheckStale() *api.Problem {
	return api.NewProblem(409, "rehearsal_stale", "Pull request moved", "GitHub no longer reports the checked pair as current.")
}

func postgresMigrationCheckPayload(req *githubdpb.WritePostgresMigrationCheckRequest) (checkRunRequest, error) {
	if req == nil || !validCIPullRequestInput(req.RepoFullName, req.PrNumber) || req.RepoId <= 0 ||
		!api.ValidAppSlug(req.AppSlug) || !ci.ValidID(req.BindingId) || !ci.ValidCommitSHA(req.BaseSha) ||
		!ci.ValidCommitSHA(req.HeadSha) || !postgresMigrationCheckCode.MatchString(req.Code) ||
		req.RunId != "" && !ci.ValidID(req.RunId) {
		return checkRunRequest{}, api.ErrValidation("Invalid PostgreSQL migration check identity.")
	}
	if req.AppRootSha256 != "" && !postgresMigrationRootHash.MatchString(req.AppRootSha256) ||
		req.LockRisksAnalyzed && req.AppRootSha256 == "" ||
		!req.LockRisksAnalyzed && (len(req.LockRisks) > 0 || req.LockRisksTruncated) ||
		len(req.LockRisks) > api.MaxHostedPostgresMigrationLockRisks {
		return checkRunRequest{}, api.ErrValidation("Invalid PostgreSQL migration lock advisories.")
	}
	var annotations []checkAnnotation
	for _, risk := range req.LockRisks {
		action := api.PostgresMigrationLockRiskAction(risk.GetCode())
		if action == "" || !api.ValidPostgresMigrationLockRiskPath(risk.GetPath()) || risk.GetLine() < 0 {
			return checkRunRequest{}, api.ErrValidation("Invalid PostgreSQL migration lock advisory.")
		}
		line := max(risk.GetLine(), 1)
		if risk.GetLine() == 0 {
			action = "File-level advisory. " + action
		}
		annotations = append(annotations, checkAnnotation{Path: risk.Path, StartLine: line, EndLine: line,
			Level: "warning", Title: risk.Code, Message: action})
	}
	name := fmt.Sprintf("Gregale / Postgres migration (%s #%d)", req.AppSlug, req.PrNumber)
	details := DashboardAppURL(req.AppSlug)
	summary := fmt.Sprintf("Advisory managed PostgreSQL rehearsal.\n\n- Base: `%s`\n- Candidate: `%s`", req.BaseSha, req.HeadSha)
	if req.Code != "" {
		summary += "\n- Code: `" + req.Code + "`"
	}
	if req.RunId != "" {
		details += "/postgres/rehearsals/" + req.RunId
		summary += "\n- Run: `" + req.RunId + "`"
	}
	if req.LockRisksAnalyzed {
		summary += fmt.Sprintf("\n- Lock-risk advisories: %d", len(annotations))
		if req.LockRisksTruncated {
			summary += " (results truncated)"
		}
	}
	if req.LockProbe != nil {
		probeSummary, err := postgresMigrationProbeSummary(req.LockProbe)
		if err != nil {
			return checkRunRequest{}, err
		}
		summary += "\n\n" + probeSummary
	}
	if req.Traffic != nil {
		trafficSummary, err := postgresMigrationTrafficSummary(req.Traffic)
		if err != nil {
			return checkRunRequest{}, err
		}
		summary += "\n\n" + trafficSummary
	}
	if req.TrafficSetup != nil {
		setupSummary, err := postgresMigrationTrafficSetupSummary(req.TrafficSetup)
		if err != nil {
			return checkRunRequest{}, err
		}
		summary += "\n\n" + setupSummary
	}
	if req.TrafficBudget != nil {
		budgetSummary, err := postgresMigrationTrafficBudgetSummary(req.TrafficBudget)
		if err != nil {
			return checkRunRequest{}, err
		}
		summary += "\n\n" + budgetSummary
	}
	if req.TrafficCoverage != nil {
		coverageSummary, err := postgresMigrationTrafficCoverageSummary(req.TrafficCoverage)
		if err != nil {
			return checkRunRequest{}, err
		}
		summary += "\n\n" + coverageSummary
	}
	if len(req.TrafficWorkloads) != 0 {
		workloads, err := postgresMigrationTrafficWorkloadSummary(req.TrafficWorkloads)
		if err != nil {
			return checkRunRequest{}, err
		}
		summary += "\n\n" + workloads
	}
	if writers := req.WriterCompatibility; writers != nil {
		writerSummary, err := postgresMigrationWriterSummary(writers)
		if err != nil {
			return checkRunRequest{}, err
		}
		summary += "\n\n" + writerSummary
	}
	summary += fmt.Sprintf("\n\nCurrent result: `gregale postgres migration status --app %s --pr %d`", req.AppSlug, req.PrNumber)
	conclusion, title := "neutral", ""
	switch req.Status {
	case "passed":
		conclusion, title = "success", "Migration and both smoke checks passed"
	case "failed":
		conclusion, title = "failure", "Migration rehearsal failed"
	case "stale":
		title = "Pull request commit pair changed"
	case "checking", "waiting", "queued", "running":
		title = "Waiting for the current migration rehearsal"
	case "blocked":
		title = "Migration rehearsal blocked"
	case "skipped":
		title = "Migration rehearsal skipped"
	case "inactive":
		title = "Pull request is inactive"
	case "expired":
		title = "Migration rehearsal expired"
	default:
		return checkRunRequest{}, api.ErrValidation("Invalid PostgreSQL migration check status.")
	}
	externalID := postgresMigrationExternalID(req)
	if req.AppRootSha256 != "" {
		raw, err := json.Marshal(annotations)
		if err != nil {
			return checkRunRequest{}, err
		}
		fingerprint := sha256.Sum256([]byte(req.BaseSha + "/" + req.AppRootSha256 + "/" + string(raw)))
		externalID = fmt.Sprintf("%s/%x", externalID, fingerprint)
	}
	return checkRunRequest{Name: name, ExternalID: externalID,
		HeadSHA: req.HeadSha, Status: "completed", Conclusion: conclusion, DetailsURL: details,
		Output: &checkRunOutput{Title: title, Summary: summary, Annotations: annotations}}, nil
}

func postgresMigrationWriterSummary(writers *githubdpb.PostgresMigrationWriterCompatibility) (string, error) {
	invalid := api.ErrValidation("Invalid PostgreSQL staged writer evidence.")
	switch writers.Status {
	case "not_configured", "pending", "blocked", "passed", "failed", "incomplete":
	default:
		return "", invalid
	}
	if writers.Code == "" || !postgresMigrationCheckCode.MatchString(writers.Code) ||
		!api.ValidPostgresMigrationLockRiskPath(writers.Path) || path.Base(path.Dir(writers.Path)) != "migrations" ||
		len(writers.Cases) > api.MaxPostgresMigrationWriterCases ||
		writers.RunId != "" && !ci.ValidID(writers.RunId) {
		return "", invalid
	}
	expected := path.Join(path.Dir(path.Dir(writers.Path)), "rehearsal/writers",
		strings.TrimSuffix(path.Base(writers.Path), ".sql")+".json")
	if writers.FixturePath != expected {
		return "", invalid
	}
	var summary strings.Builder
	fmt.Fprintf(&summary, "Staged writer compatibility (advisory): **%s** (`%s`)\n\n```text\nMigration %s\nFixture %s\n```",
		strings.ReplaceAll(writers.Status, "_", " "), writers.Code, strconv.QuoteToASCII(writers.Path), strconv.QuoteToASCII(writers.FixturePath))
	if writers.RunId != "" {
		fmt.Fprintf(&summary, "\n\nWriter run `%s`", writers.RunId)
	}
	seen := make(map[string]bool, len(writers.Cases))
	for _, item := range writers.Cases {
		if !api.ValidPostgresMigrationWorkloadName(item.GetName()) || seen[item.Name] ||
			item.Code == "" || !postgresMigrationCheckCode.MatchString(item.Code) {
			return "", invalid
		}
		switch item.Status {
		case "passed", "failed", "unavailable", "not_run":
		default:
			return "", invalid
		}
		switch item.Check {
		case "", "write", "parity", "legacy_read":
		default:
			return "", invalid
		}
		seen[item.Name] = true
		fmt.Fprintf(&summary, "\n- `%s` **%s** (`%s`)", item.Name, strings.ReplaceAll(item.Status, "_", " "), item.Code)
		if item.Check != "" {
			fmt.Fprintf(&summary, " · `%s`", item.Check)
		}
	}
	return summary.String(), nil
}

func postgresMigrationTrafficWorkloadSummary(workloads []*githubdpb.PostgresMigrationTrafficWorkload) (string, error) {
	invalid := api.ErrValidation("Invalid PostgreSQL migration traffic workloads.")
	if len(workloads) > api.MaxPostgresMigrationTrafficWorkloads {
		return "", invalid
	}
	var summary strings.Builder
	seen := make(map[string]bool, len(workloads))
	for _, workload := range workloads {
		if !api.ValidPostgresMigrationWorkloadName(workload.GetName()) || seen[workload.Name] ||
			workload.Path != "" && !api.ValidPostgresMigrationLockRiskPath(workload.Path) {
			return "", invalid
		}
		seen[workload.Name] = true
		switch workload.Status {
		case "unmeasured", "passed", "failed":
		default:
			return "", invalid
		}
		fmt.Fprintf(&summary, "\n\nWorkload `%s`: **%s**", workload.Name, workload.Status)
		if workload.Budget != nil {
			budget, err := postgresMigrationTrafficBudgetSummary(workload.Budget)
			if err != nil {
				return "", err
			}
			summary.WriteString("\n\n" + budget)
		}
		if workload.Coverage != nil {
			coverage, err := postgresMigrationTrafficCoverageSummary(workload.Coverage)
			if err != nil {
				return "", err
			}
			summary.WriteString("\n\n" + coverage)
		}
	}
	return strings.TrimSpace(summary.String()), nil
}

func postgresMigrationTrafficCoverageSummary(coverage *githubdpb.PostgresMigrationTrafficCoverage) (string, error) {
	invalid := api.ErrValidation("Invalid PostgreSQL migration traffic coverage.")
	if coverage.ProbeLimit != api.MaxPostgresMigrationTrafficProbes || len(coverage.Files) > api.MaxHostedPostgresMigrationLockRisks {
		return "", invalid
	}
	var summary strings.Builder
	fmt.Fprintf(&summary, "Traffic coverage across flagged migration files (up to %d probes)", coverage.ProbeLimit)
	switch coverage.AnalysisCode {
	case api.PostgresMigrationTrafficAnalysisTruncated, api.PostgresMigrationTrafficAnalysisUnavailable:
		fmt.Fprintf(&summary, "\n\nAnalysis: `%s`", coverage.AnalysisCode)
	case "":
	default:
		return "", invalid
	}
	if len(coverage.Files) == 0 {
		return summary.String() + "\n\nNo eligible migration files.", nil
	}
	summary.WriteString("\n\n```text\n")
	for _, file := range coverage.Files {
		if !api.ValidPostgresMigrationLockRiskPath(file.GetPath()) || file.GetCode() == "" || !postgresMigrationCheckCode.MatchString(file.GetCode()) {
			return "", invalid
		}
		switch file.Status {
		case "passed", "failed", "unmeasured":
		default:
			return "", invalid
		}
		fmt.Fprintf(&summary, "%s %.220s (%s)", file.Status, strconv.QuoteToASCII(file.Path), file.Code)
		if budget := file.Budget; budget != nil && file.Status == "failed" {
			if _, err := postgresMigrationTrafficBudgetSummary(budget); err != nil || budget.Path != file.Path ||
				budget.Code != file.Code || budget.LimitMs == nil {
				return "", invalid
			}
			fmt.Fprintf(&summary, ", %s limit %d ms", budget.Operation, *budget.LimitMs)
			if budget.ObservedMs != nil {
				fmt.Fprintf(&summary, ", observed %d ms extra", *budget.ObservedMs)
			}
		}
		summary.WriteByte('\n')
	}
	return summary.String() + "```", nil
}

func postgresMigrationTrafficBudgetSummary(budget *githubdpb.PostgresMigrationTrafficBudget) (string, error) {
	invalid := api.ErrValidation("Invalid PostgreSQL migration traffic budget.")
	decision := api.DescribePostgresMigrationTrafficBudget(budget.Code)
	if decision.Status == "" {
		return "", invalid
	}
	summary := "Traffic budget: **" + strings.ReplaceAll(decision.Status, "_", " ") + "** (`" + budget.Code + "`)"
	if budget.Workload != "" {
		if !api.ValidPostgresMigrationWorkloadName(budget.Workload) {
			return "", invalid
		}
		summary += " for workload `" + budget.Workload + "`"
	}
	if decision.Status == "failed" {
		if !api.ValidPostgresMigrationLockRiskPath(budget.Path) ||
			(budget.Operation != "read" && budget.Operation != "write") || budget.LimitMs == nil || *budget.LimitMs < 0 {
			return "", invalid
		}
		summary += "\n\n```text\nMigration " + strconv.QuoteToASCII(budget.Path) + "\n```"
		switch budget.Code {
		case api.PostgresMigrationTrafficLockTimeout:
			if *budget.LimitMs != api.PostgresMigrationTrafficLockBudgetMS || budget.ObservedMs != nil {
				return "", invalid
			}
			summary += fmt.Sprintf("\n\nThe migration blocked the synthetic %s until its %d ms lock timeout.", budget.Operation, *budget.LimitMs)
		case api.PostgresMigrationTrafficLatencyExceeded:
			if budget.ObservedMs == nil || *budget.ObservedMs <= *budget.LimitMs {
				return "", invalid
			}
			summary += fmt.Sprintf("\n\nThe synthetic %s took %d ms longer than its baseline (limit %d ms).", budget.Operation, *budget.ObservedMs, *budget.LimitMs)
		}
	} else if budget.Path != "" || budget.Operation != "" || budget.LimitMs != nil || budget.ObservedMs != nil {
		return "", invalid
	}
	return summary + "\n\n" + decision.NextAction, nil
}

func postgresMigrationTrafficSetupSummary(setup *githubdpb.PostgresMigrationTrafficSetup) (string, error) {
	invalid := api.ErrValidation("Invalid PostgreSQL migration traffic setup.")
	action := api.PostgresMigrationTrafficSetupAction(setup.Status, setup.Code)
	if action == "" || setup.Code == "" || !postgresMigrationCheckCode.MatchString(setup.Code) ||
		len(setup.Path) > 1024 || setup.Revision != "" && setup.Revision != "base" && setup.Revision != "head" {
		return "", invalid
	}
	summary := "Traffic setup: **" + strings.ReplaceAll(setup.Status, "_", " ") + "** (`" + setup.Code + "`)"
	if setup.Path != "" {
		summary += "\n\n```text\nFile " + strconv.QuoteToASCII(setup.Path)
		if setup.Revision != "" {
			summary += "\nRevision " + setup.Revision
		}
		summary += "\n```"
	}
	summary += "\n\n" + action
	if setup.MeasurementStatus == "" && setup.MeasurementCode == "" {
		return summary, nil
	}
	action = api.PostgresMigrationTrafficMeasurementAction(setup.MeasurementStatus, setup.MeasurementCode)
	if setup.Status != api.PostgresMigrationTrafficSetupEnabled || action == "" ||
		setup.MeasurementCode == "" || !postgresMigrationCheckCode.MatchString(setup.MeasurementCode) {
		return "", invalid
	}
	summary += "\n\nTraffic measurement: **" + strings.ReplaceAll(setup.MeasurementStatus, "_", " ") +
		"** (`" + setup.MeasurementCode + "`)\n\n" + action
	return summary, nil
}

func postgresMigrationTrafficSummary(traffic *githubdpb.PostgresMigrationTraffic) (string, error) {
	invalid := api.ErrValidation("Invalid PostgreSQL migration traffic evidence.")
	if traffic.LockBudgetMs != api.PostgresMigrationTrafficLockBudgetMS ||
		traffic.Path != "" && !api.ValidPostgresMigrationLockRiskPath(traffic.Path) {
		return "", invalid
	}
	switch traffic.Outcome {
	case api.PostgresMigrationTrafficMeasured:
		if traffic.Code != "" || traffic.Path == "" || traffic.Baseline == nil || traffic.During == nil {
			return "", invalid
		}
	case api.PostgresMigrationTrafficNotMeasured:
		if traffic.Code == "" || !postgresMigrationCheckCode.MatchString(traffic.Code) || traffic.During != nil {
			return "", invalid
		}
	default:
		return "", invalid
	}

	var summary strings.Builder
	summary.WriteString("Migration traffic rehearsal: **" + strings.ReplaceAll(traffic.Outcome, "_", " ") + "**")
	if traffic.Code != "" {
		summary.WriteString(" (`" + traffic.Code + "`)")
	}
	if traffic.Path == "" {
		return summary.String(), nil
	}
	_, _ = fmt.Fprintf(&summary, "\n\n```text\nMigration %s\nWorkload lock budget %d ms\n", strconv.QuoteToASCII(traffic.Path), traffic.LockBudgetMs)
	for _, phase := range []struct {
		label string
		stats *githubdpb.PostgresMigrationTrafficPhase
	}{{"Baseline", traffic.Baseline}, {"During", traffic.During}} {
		if phase.stats == nil {
			continue
		}
		for _, operation := range []struct {
			label  string
			sample *githubdpb.PostgresMigrationTrafficSample
		}{{"read", phase.stats.Read}, {"write", phase.stats.Write}} {
			sample := operation.sample
			if sample == nil {
				_, _ = fmt.Fprintf(&summary, "%s %s: unmeasured\n", phase.label, operation.label)
				continue
			}
			if sample.DurationMs < 0 || sample.Status == "" || !postgresMigrationCheckCode.MatchString(sample.Status) ||
				sample.BlockedByMigration && (!sample.LockWaitObserved || phase.label == "Baseline") {
				return "", invalid
			}
			_, _ = fmt.Fprintf(&summary, "%s %s: %s (%d ms)", phase.label, operation.label, sample.Status, sample.DurationMs)
			switch {
			case sample.BlockedByMigration:
				summary.WriteString(", blocked by migration")
			case sample.LockWaitObserved:
				summary.WriteString(", lock wait observed")
			}
			summary.WriteByte('\n')
		}
	}
	summary.WriteString("```")
	return summary.String(), nil
}

func postgresMigrationProbeSummary(probe *githubdpb.PostgresMigrationLockProbe) (string, error) {
	invalid := api.ErrValidation("Invalid PostgreSQL migration lock probe.")
	switch probe.Outcome {
	case api.PostgresMigrationContentionObserved, api.PostgresMigrationNoContentionObserved:
		if probe.Code != "" || probe.Path == "" {
			return "", invalid
		}
	case api.PostgresMigrationLockProbeSkipped:
		if probe.Code == "" || !postgresMigrationCheckCode.MatchString(probe.Code) {
			return "", invalid
		}
	default:
		return "", invalid
	}
	summary := "Synthetic writer lock probe: **" + strings.ReplaceAll(probe.Outcome, "_", " ") + "**"
	if probe.Code != "" {
		summary += " (`" + probe.Code + "`)"
	}
	if probe.Path == "" {
		if probe.Line != 0 || probe.Schema != "" || probe.Table != "" || probe.LockBudgetMs != 0 {
			return "", invalid
		}
		return summary, nil
	}
	if !api.ValidPostgresMigrationLockRiskPath(probe.Path) || probe.Line <= 0 || probe.Table == "" ||
		len(probe.Schema) > 63 || len(probe.Table) > 63 || probe.LockBudgetMs != api.PostgresMigrationLockBudgetMS {
		return "", invalid
	}
	table := strconv.QuoteToASCII(probe.Table)
	if probe.Schema != "" {
		table = strconv.QuoteToASCII(probe.Schema) + "." + table
	}
	// A code fence contains the repository path and PostgreSQL identifiers.
	// Each untrusted value is quoted and cannot start a new fence.
	summary += fmt.Sprintf("\n\n```text\nMigration %s line %d\nTable %s\nLock budget %d ms\n```\n%s",
		strconv.QuoteToASCII(probe.Path), probe.Line, table, probe.LockBudgetMs,
		api.PostgresMigrationLockRiskAction(api.PostgresMigrationIndexBuildBlocksWrites))
	return summary, nil
}
