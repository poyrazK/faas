// adr: 20261130160000 — data-api cron schedules jobs that call one exposed
// function as the cron identity, on platform app crons.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	dataAPICronUsage       = "usage: gregale data-api cron <add|list|run|runs|remove> NAME ..."
	dataAPICronAddUsage    = "usage: gregale data-api cron add NAME JOB --call SCHEMA.FUNCTION --schedule CRON [--args JSON] [--as SUBJECT] [--timezone TZ] [--alert CHANNEL[,...]|off] [--alert-after N]"
	dataAPICronListUsage   = "usage: gregale data-api cron list NAME"
	dataAPICronRunUsage    = "usage: gregale data-api cron run NAME JOB [--wait DURATION]"
	dataAPICronRunsUsage   = "usage: gregale data-api cron runs NAME JOB [--limit N]"
	dataAPICronRemoveUsage = "usage: gregale data-api cron remove NAME JOB"
	dataAPIJobSecretPrefix = "DATA_API_JOB_"
	dataAPIJobAlertPrefix  = "data-api-job-"
	dataAPICronPoll        = 2 * time.Second
)

var dataAPIJobName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,` + strconv.Itoa(api.DataAPIJobNameMaxLen-1) + `}$`)

// dataAPIJobSpec is what cron add stores: the definition the runtime runs and
// the schedule and alert the platform keeps.
type dataAPIJobSpec struct {
	Name, Function, Subject, Schedule, Timezone string
	Args                                        json.RawMessage
	// Alert names notification channels; nil keeps the job's alert as it
	// is and an empty list removes it.
	Alert      []string
	AlertAfter int
}

// dataAPIJob is one scheduled job as cron list shows it.
type dataAPIJob struct {
	Name        string `json:"name"`
	Function    string `json:"function"`
	Subject     string `json:"subject,omitempty"`
	Schedule    string `json:"schedule"`
	Timezone    string `json:"timezone,omitempty"`
	Enabled     bool   `json:"enabled"`
	CronID      string `json:"cron_id"`
	LastFiredAt string `json:"last_fired_at,omitempty"`
	AlertRuleID string `json:"alert_rule_id,omitempty"`
}

type dataAPICronAddReceipt struct {
	App       string     `json:"app"`
	Job       dataAPIJob `json:"job"`
	Created   bool       `json:"created"`
	Restarted bool       `json:"restarted"`
	Parked    bool       `json:"parked"`
}

func cmdDataAPICron(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, dataAPICronUsage, "data-api")
		return 1
	}
	switch args[0] {
	case "add":
		return cmdDataAPICronAdd(args[1:])
	case "list":
		return cmdDataAPICronList(args[1:])
	case "run":
		return cmdDataAPICronRun(args[1:])
	case "runs":
		return cmdDataAPICronRuns(args[1:])
	case "remove":
		return cmdDataAPICronRemove(args[1:])
	}
	PrintUsage(os.Stderr, dataAPICronUsage, "data-api")
	return 1
}

func cmdDataAPICronAdd(args []string) int {
	fs := newFlagSet("data-api cron add", flag.ContinueOnError)
	call := fs.String("call", "", "the exposed function to call, SCHEMA.FUNCTION")
	schedule := fs.String("schedule", "", "cron schedule, 5 fields (e.g. \"0 3 * * *\")")
	rawArgs := fs.String("args", "", "JSON object of arguments for the function")
	subject := fs.String("as", "", "JWT subject the job acts as under RLS (default: none)")
	timezone := fs.String("timezone", "", "IANA timezone for the schedule (default UTC)")
	alert := fs.String("alert", "", "notification channels (id or name, comma-separated) to alert when runs fail, or off")
	alertAfter := fs.Int("alert-after", 1, "failed runs within 24h that fire the alert")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 2 || !api.ValidAppSlug(fs.Arg(0)) || *call == "" || *schedule == "" {
		PrintUsage(os.Stderr, dataAPICronAddUsage, "data-api")
		return 1
	}
	spec, err := dataAPIJobSpecFromFlags(fs.Arg(1), *call, *rawArgs, *subject, *schedule, *timezone, *alert, *alertAfter)
	if err != nil {
		return printErr("Invalid job", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	receipt, err := dataAPICronAdd(context.Background(), client, fs.Arg(0), spec)
	if err != nil {
		return printErr("Could not schedule the job", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	_, _ = fmt.Fprint(osStdout, dataAPICronAddText(receipt))
	return 0
}

// dataAPIJobSpecFromFlags validates cron add's flags into a job.
func dataAPIJobSpecFromFlags(name, call, rawArgs, subject, schedule, timezone, alert string, alertAfter int) (dataAPIJobSpec, error) {
	spec := dataAPIJobSpec{Name: name, Function: call, Subject: subject, Schedule: strings.TrimSpace(schedule), Timezone: timezone, AlertAfter: alertAfter}
	if !dataAPIJobName.MatchString(name) {
		return spec, fmt.Errorf("job name %q must be lowercase letters, digits and _, starting with a letter, at most %d characters", name, api.DataAPIJobNameMaxLen)
	}
	if schema, function, ok := strings.Cut(call, "."); !ok || !dataAPIIdentifier(schema) || !dataAPIIdentifier(function) {
		return spec, fmt.Errorf("--call %q must be SCHEMA.FUNCTION in lowercase", call)
	}
	if rawArgs != "" {
		var object map[string]json.RawMessage
		if json.Unmarshal([]byte(rawArgs), &object) != nil || object == nil {
			return spec, errors.New("--args must be a JSON object, e.g. '{\"days\":30}'")
		}
		if len(rawArgs) > api.DataAPIJobArgsMaxBytes {
			return spec, fmt.Errorf("--args is %d bytes; at most %d", len(rawArgs), api.DataAPIJobArgsMaxBytes)
		}
		spec.Args = json.RawMessage(rawArgs)
	}
	if subject != "" && (len(subject) > 255 || strings.ContainsFunc(subject, func(r rune) bool { return r < 0x20 || r == 0x7f })) {
		return spec, errors.New("--as must be at most 255 bytes without control characters")
	}
	if len(strings.Fields(spec.Schedule)) != 5 {
		return spec, fmt.Errorf("--schedule %q must have 5 fields: minute hour day month weekday", schedule)
	}
	switch {
	case alert == "off":
		spec.Alert = []string{}
	case alert != "":
		spec.Alert = splitColumns(alert)
	}
	if alertAfter < 1 || alertAfter > 1000 {
		return spec, errors.New("--alert-after must be 1 to 1000")
	}
	return spec, nil
}

func dataAPIIdentifier(s string) bool {
	return s != "" && len(s) <= 63 && strings.Trim(s, "abcdefghijklmnopqrstuvwxyz0123456789_") == "" && (s[0] < '0' || s[0] > '9')
}

// dataAPIJobPath is the job's cron path. call and as mirror the definition
// so lists can show it; the runtime refuses a path that differs.
func dataAPIJobPath(name, function, subject string) string {
	query := url.Values{"call": {function}}
	if subject != "" {
		query.Set("as", subject)
	}
	return api.DataAPIJobsPathPrefix + name + "?" + query.Encode()
}

// parseDataAPIJobCron reads a job from its cron, or reports it is not one.
func parseDataAPIJobCron(c api.CronResponse) (dataAPIJob, bool) {
	rest, ok := strings.CutPrefix(c.Path, api.DataAPIJobsPathPrefix)
	if !ok {
		return dataAPIJob{}, false
	}
	name, rawQuery, _ := strings.Cut(rest, "?")
	query, err := url.ParseQuery(rawQuery)
	if err != nil || !dataAPIJobName.MatchString(name) {
		return dataAPIJob{}, false
	}
	return dataAPIJob{Name: name, Function: query.Get("call"), Subject: query.Get("as"), Schedule: c.Schedule, Timezone: c.Timezone,
		Enabled: c.Enabled, CronID: c.ID, LastFiredAt: c.LastFiredAt}, true
}

// dataAPIJobs lists the app's jobs with their alert rules.
func dataAPIJobs(ctx context.Context, client *api.Client, slug string) ([]dataAPIJob, error) {
	crons, err := client.ListCrons(ctx, slug)
	if err != nil {
		return nil, fmt.Errorf("list crons: %w", err)
	}
	rules, err := dataAPIJobAlertRules(ctx, client, slug)
	if err != nil {
		return nil, err
	}
	jobs := []dataAPIJob{}
	for _, c := range crons {
		job, ok := parseDataAPIJobCron(c)
		if !ok {
			continue
		}
		if i := slices.IndexFunc(rules, func(r api.AlertRuleResponse) bool { return r.Name == dataAPIJobAlertPrefix+job.Name }); i >= 0 {
			job.AlertRuleID = rules[i].ID
		}
		jobs = append(jobs, job)
	}
	slices.SortFunc(jobs, func(a, b dataAPIJob) int { return strings.Compare(a.Name, b.Name) })
	return jobs, nil
}

func dataAPIJobNamed(ctx context.Context, client *api.Client, slug, name string) (dataAPIJob, error) {
	jobs, err := dataAPIJobs(ctx, client, slug)
	if err != nil {
		return dataAPIJob{}, err
	}
	if i := slices.IndexFunc(jobs, func(j dataAPIJob) bool { return j.Name == name }); i >= 0 {
		return jobs[i], nil
	}
	return dataAPIJob{}, fmt.Errorf("%s has no job %s; list them with `gregale data-api cron list %s`: %w", slug, name, slug, errDataAPIJobNotFound)
}

// errDataAPIJobNotFound marks a job that does not exist; any other lookup
// error (a failed cron or alert-rule list) must not read as "absent".
var errDataAPIJobNotFound = errors.New("no such job")

// dataAPICronAdd stores the job's definition, creates or updates its cron and
// alert, then restarts the API so the runtime reads the definition.
func dataAPICronAdd(ctx context.Context, client *api.Client, slug string, spec dataAPIJobSpec) (dataAPICronAddReceipt, error) {
	receipt := dataAPICronAddReceipt{App: slug}
	app, err := client.GetApp(ctx, slug)
	if err != nil {
		return receipt, err
	}
	channels, err := dataAPIAlertChannels(ctx, client, spec.Alert)
	if err != nil {
		return receipt, err
	}
	definition, _ := json.Marshal(struct {
		Function string          `json:"function"`
		Args     json.RawMessage `json:"args,omitempty"`
		Subject  string          `json:"subject,omitempty"`
	}{spec.Function, spec.Args, spec.Subject})
	if err := client.SetSecretWithScope(ctx, slug, dataAPIJobSecretPrefix+strings.ToUpper(spec.Name), string(definition), api.DefaultEnvScope); err != nil {
		return receipt, fmt.Errorf("store the job definition: %w", err)
	}
	cron, created, err := upsertDataAPIJobCron(ctx, client, slug, app.ID, spec)
	if err != nil {
		return receipt, err
	}
	receipt.Created = created
	receipt.Job, _ = parseDataAPIJobCron(cron)
	if receipt.Job.AlertRuleID, err = setDataAPIJobAlert(ctx, client, slug, cron.ID, spec, channels); err != nil {
		return receipt, err
	}
	if _, receipt.Parked, err = restartDataAPISettings(ctx, client, slug); err != nil {
		return receipt, fmt.Errorf("the job is scheduled but the API did not restart, so it runs the old definition until it does (`gregale data-api refresh %s`): %w", slug, err)
	}
	receipt.Restarted = !receipt.Parked
	return receipt, nil
}

func upsertDataAPIJobCron(ctx context.Context, client *api.Client, slug, appID string, spec dataAPIJobSpec) (api.CronResponse, bool, error) {
	path := dataAPIJobPath(spec.Name, spec.Function, spec.Subject)
	existing, err := dataAPIJobNamed(ctx, client, slug, spec.Name)
	if err != nil && !errors.Is(err, errDataAPIJobNotFound) {
		// Creating on a failed lookup would add a second cron for a job
		// that may already exist, so it runs twice per tick.
		return api.CronResponse{}, false, fmt.Errorf("look up the job: %w", err)
	}
	skip, enabled := true, true
	if err == nil {
		update := api.UpdateCronRequest{Schedule: &spec.Schedule, Path: &path, Enabled: &enabled, SkipIfRunning: &skip}
		if spec.Timezone != "" {
			update.Timezone = &spec.Timezone
		}
		cron, err := client.UpdateCron(ctx, existing.CronID, update)
		return cron, false, err
	}
	// A path cron takes no timeout_seconds (apid refuses it: command crons
	// only); the job runs within the Data API's request deadline.
	cron, err := client.CreateCron(ctx, slug, api.CreateCronRequest{AppID: appID, Schedule: spec.Schedule, Path: path, Timezone: spec.Timezone,
		SkipIfRunning: &skip})
	return cron, true, err
}

// dataAPIJobAlertRules lists the app's alert rules; a plan without alert
// rules (402) has none, which must not hide its jobs.
func dataAPIJobAlertRules(ctx context.Context, client *api.Client, slug string) ([]api.AlertRuleResponse, error) {
	rules, err := client.ListAlertRules(ctx, slug)
	var problem *api.APIError
	if errors.As(err, &problem) && problem.Problem.Status == http.StatusPaymentRequired {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list alert rules: %w", err)
	}
	return rules, nil
}

// dataAPIAlertChannels resolves channel ids or names; nil means unchanged.
func dataAPIAlertChannels(ctx context.Context, client *api.Client, wanted []string) ([]string, error) {
	if len(wanted) == 0 {
		return wanted, nil
	}
	channels, err := client.ListNotificationChannels(ctx)
	if err != nil {
		return nil, fmt.Errorf("list notification channels: %w", err)
	}
	ids := make([]string, 0, len(wanted))
	for _, want := range wanted {
		var match []string
		for _, ch := range channels {
			if ch.ID == want || ch.Name == want {
				match = append(match, ch.ID)
			}
		}
		if len(match) != 1 {
			return nil, fmt.Errorf("no single notification channel %q; add one with `gregale alert channel create --name NAME --kind email|slack|pagerduty`", want)
		}
		ids = append(ids, match[0])
	}
	return ids, nil
}

// setDataAPIJobAlert replaces the job's alert rule when channels were given
// (an empty list removes it) and returns the rule now in place.
func setDataAPIJobAlert(ctx context.Context, client *api.Client, slug, cronID string, spec dataAPIJobSpec, channels []string) (string, error) {
	rules, err := dataAPIJobAlertRules(ctx, client, slug)
	if err != nil {
		return "", err
	}
	current := ""
	if i := slices.IndexFunc(rules, func(r api.AlertRuleResponse) bool { return r.Name == dataAPIJobAlertPrefix+spec.Name }); i >= 0 {
		current = rules[i].ID
	}
	if spec.Alert == nil {
		return current, nil
	}
	if current != "" {
		if err := client.DeleteAlertRule(ctx, slug, current); err != nil {
			return "", fmt.Errorf("replace the job's alert: %w", err)
		}
	}
	if len(channels) == 0 {
		return "", nil
	}
	rule, err := client.CreateAlertRule(ctx, slug, api.CreateAlertRuleRequest{Name: dataAPIJobAlertPrefix + spec.Name, Metric: "failed_invocations",
		Comparison: "gte", Threshold: float64(spec.AlertAfter), WindowSpec: api.DataAPIJobAlertWindow, FailureSource: "cron", CronID: cronID, ChannelIDs: channels})
	if err != nil {
		return "", fmt.Errorf("create the job's alert: %w", err)
	}
	return rule.ID, nil
}

func dataAPICronAddText(receipt dataAPICronAddReceipt) string {
	var b strings.Builder
	verb := "Updated"
	if receipt.Created {
		verb = "Scheduled"
	}
	fmt.Fprintf(&b, "%s job %s on %s: %s calls %s", verb, receipt.Job.Name, receipt.App, dataAPIJobWhen(receipt.Job), receipt.Job.Function)
	if receipt.Job.Subject != "" {
		fmt.Fprintf(&b, " as %s", receipt.Job.Subject)
	}
	b.WriteString(".\n")
	if receipt.Job.AlertRuleID != "" {
		fmt.Fprintf(&b, "Failed runs alert through rule %s.\n", receipt.Job.AlertRuleID)
	}
	if receipt.Parked {
		b.WriteString(dataAPIParkedSettingsNote + "\n")
	}
	fmt.Fprintf(&b, "Try it now with `gregale data-api cron run %s %s`.\n", receipt.App, receipt.Job.Name)
	return b.String()
}

func dataAPIJobWhen(job dataAPIJob) string {
	when := "\"" + job.Schedule + "\""
	if job.Timezone != "" && job.Timezone != "UTC" {
		when += " " + job.Timezone
	}
	return when
}
