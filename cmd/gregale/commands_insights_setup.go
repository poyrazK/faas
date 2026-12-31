// adr: 20261231200000 — analytics on a website in one command.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	insightSetupPageEvent    = "page_viewed"
	insightSetupPageProperty = "path"
	insightSetupKeyName      = "website"
	insightSetupWait         = 10 * time.Minute
)

// insightSetupPoll is how often setup looks for the first event.
var insightSetupPoll = 3 * time.Second

type insightSetupFlags struct {
	project, environment, keyName *string
	wait                          *time.Duration
	origins, events, properties   repeatedFlag
}

// insightSetupReceipt is `insight setup --json`.
type insightSetupReceipt struct {
	Project        string                 `json:"project"`
	Environment    string                 `json:"environment"`
	ProjectCreated bool                   `json:"project_created"`
	Events         []string               `json:"events"`
	Properties     []string               `json:"properties"`
	Key            api.AnalyticsIngestKey `json:"key"`
	KeyReused      bool                   `json:"key_reused"`
	Snippet        string                 `json:"snippet"`
	FirstEvent     *api.InsightEventName  `json:"first_event,omitempty"`
}

// cmdInsightSetup creates what a website needs to send visitors' events:
// the project, the event names, a browser key and the page snippet. It is
// safe to run again.
func cmdInsightSetup(args []string) int {
	fs := newFlagSet("insights-setup", flag.ContinueOnError)
	f := insightSetupFlags{
		project:     fs.String("project", "", "project slug; created when it does not exist"),
		environment: fs.String("environment", "production", "named project environment"),
		keyName:     fs.String("key-name", insightSetupKeyName, "name of the browser key"),
		wait:        fs.Duration("wait", insightSetupWait, "wait this long for the first event; 0 does not wait"),
	}
	fs.Var(&f.origins, "origin", "page origin such as https://shop.example (repeatable)")
	fs.Var(&f.events, "event", "another event name your pages will send (repeatable)")
	fs.Var(&f.properties, "property", "another property key your events will carry (repeatable)")
	positionals, err := parseInterleaved(fs, args)
	if err != nil {
		return 1
	}
	defaultLinkedProject(f.project)
	if *f.project == "" || len(f.origins) == 0 || len(positionals) != 0 {
		PrintUsage(os.Stderr, "gregale insight setup --project SLUG --origin https://shop.example [--event NAME] [--property KEY]", "insights")
		return 1
	}
	if !api.ValidProjectSlug(*f.project) {
		return printErr("Invalid project slug", fmt.Errorf("%q does not match the project slug contract", *f.project))
	}
	if !flagWasSet(fs, "wait") && !insightSetupWaits() {
		*f.wait = 0
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	return runInsightSetup(context.Background(), client, f)
}

// insightSetupWaits: only a person at a terminal is about to paste a snippet.
func insightSetupWaits() bool {
	return !jsonOutput && !nonInteractive && stdinIsTerminal() && term.IsTerminal(int(os.Stdout.Fd()))
}

func runInsightSetup(ctx context.Context, client *Client, f insightSetupFlags) int {
	receipt, err := insightSetup(ctx, client, f)
	if err != nil {
		return printErr("Analytics setup failed", err)
	}
	before, err := insightEventsSeen(ctx, client, receipt.Project, receipt.Environment)
	if err != nil {
		return printErr("Analytics setup failed", err)
	}
	if !jsonOutput {
		printInsightSetup(receipt)
	}
	if *f.wait > 0 {
		if !jsonOutput {
			_, _ = fmt.Fprintf(osStdout, "\nWaiting up to %s for the first event (Ctrl-C stops waiting; the setup stays)...\n", *f.wait)
		}
		receipt.FirstEvent, err = waitInsightEvent(ctx, client, receipt, before, *f.wait)
		if err != nil {
			return printErr("Could not check for events", err)
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	return printInsightSetupResult(receipt, *f.wait > 0)
}

func insightSetup(ctx context.Context, client *Client, f insightSetupFlags) (insightSetupReceipt, error) {
	receipt := insightSetupReceipt{Project: *f.project, Environment: *f.environment}
	if _, err := client.GetProject(ctx, receipt.Project); isNotFound(err) {
		if _, err := client.CreateProject(ctx, api.CreateProjectRequest{Slug: receipt.Project}); err != nil {
			return receipt, fmt.Errorf("create project %s: %w", receipt.Project, err)
		}
		receipt.ProjectCreated = true
	} else if err != nil {
		return receipt, fmt.Errorf("read project %s: %w", receipt.Project, err)
	}
	names, err := client.RegisterProjectInsightEventNames(ctx, receipt.Project, receipt.Environment, api.RegisterInsightEventNamesRequest{
		Events: append([]string{insightSetupPageEvent}, f.events...), Properties: append([]string{insightSetupPageProperty}, f.properties...)})
	if err != nil {
		return receipt, fmt.Errorf("register event names: %w", err)
	}
	receipt.Events, receipt.Properties = names.Events, names.Properties
	if receipt.Key, receipt.KeyReused, err = insightSetupKey(ctx, client, f); err != nil {
		return receipt, err
	}
	receipt.Snippet = insightSnippet(client.BaseURL(), receipt.Key)
	return receipt, nil
}

// insightSetupKey reuses the browser key an earlier setup created for the
// same origins. The API returns a key's text only once, so the snippet of a
// reused key needs it filled in.
func insightSetupKey(ctx context.Context, client *Client, f insightSetupFlags) (api.AnalyticsIngestKey, bool, error) {
	keys, err := client.ListProjectAnalyticsIngestKeys(ctx, *f.project, *f.environment)
	if err != nil {
		return api.AnalyticsIngestKey{}, false, fmt.Errorf("list ingest keys: %w", err)
	}
	for _, k := range keys.Keys {
		if k.Kind != "browser" || k.Name != *f.keyName {
			continue
		}
		for _, origin := range f.origins {
			if !slices.Contains(k.AllowedOrigins, strings.ToLower(strings.TrimSuffix(strings.TrimSpace(origin), "/"))) {
				return k, false, fmt.Errorf("browser key %s allows %s, not %s; pass --key-name NAME for a second key, or delete this one first: gregale insight key delete %s --project %s",
					k.Name, strings.Join(k.AllowedOrigins, ", "), origin, k.ID, *f.project)
			}
		}
		return k, true, nil
	}
	key, err := client.CreateProjectAnalyticsIngestKey(ctx, *f.project, *f.environment,
		api.CreateAnalyticsIngestKeyRequest{Kind: "browser", Name: *f.keyName, AllowedOrigins: f.origins})
	if err != nil {
		return key, false, fmt.Errorf("create browser key: %w", err)
	}
	return key, false, nil
}

// insightSnippet is the visitor snippet of docs/flags.md, with the key in it.
// The visitor id is random and stays in the page's storage; no cookies.
func insightSnippet(baseURL string, key api.AnalyticsIngestKey) string {
	text := key.Key
	if text == "" {
		text = key.KeyPrefix + "_YOUR_KEY"
	}
	return strings.NewReplacer("{{URL}}", strings.TrimSuffix(baseURL, "/")+"/v1/events", "{{KEY}}", text,
		"{{EVENT}}", insightSetupPageEvent, "{{PROPERTY}}", insightSetupPageProperty).Replace(`<script>
  window.gregaleVisit = (function (key) {
    var id;
    try {
      id = localStorage.getItem("visitor_id");
      if (!id) {
        id = "anon_" + crypto.randomUUID();
        localStorage.setItem("visitor_id", id);
      }
    } catch (e) {
      id = id || "anon_" + Math.random().toString(36).slice(2);
    }
    return function (name, properties) {
      fetch("{{URL}}", {
        method: "POST", keepalive: true,
        headers: { "Authorization": "Bearer " + key, "Content-Type": "application/json" },
        body: JSON.stringify({ events: [{ name: name, subject: id, properties: properties || {},
                                          at: new Date().toISOString() }] })
      }).catch(function () {});
    };
  })("{{KEY}}");
  gregaleVisit("{{EVENT}}", { {{PROPERTY}}: location.pathname });
</script>`)
}

func printInsightSetup(r insightSetupReceipt) {
	if r.ProjectCreated {
		PrintOK(osStdout, "Created project %s", r.Project)
	}
	PrintOK(osStdout, "Registered events %s and properties %s", strings.Join(r.Events, ", "), strings.Join(r.Properties, ", "))
	if r.KeyReused {
		PrintOK(osStdout, "Browser key %s exists (%s…); use the key you saved when it was created", r.Key.Name, r.Key.KeyPrefix)
	} else {
		PrintOK(osStdout, "Created browser key %s for %s; it is safe in a public page", r.Key.Name, strings.Join(r.Key.AllowedOrigins, ", "))
	}
	_, _ = fmt.Fprintf(osStdout, "\nPaste this before </head> on every page:\n\n%s\n", r.Snippet)
	for _, name := range r.Events {
		if name != insightSetupPageEvent {
			_, _ = fmt.Fprintf(osStdout, "\nSend %s when it happens: gregaleVisit(%q)", name, name)
		}
	}
	if len(r.Events) > 1 {
		_, _ = fmt.Fprintln(osStdout)
	}
}

func printInsightSetupResult(r insightSetupReceipt, waited bool) int {
	switch {
	case r.FirstEvent != nil:
		PrintOK(osStdout, "First event arrived: %s", r.FirstEvent.Name)
		_, _ = fmt.Fprintf(osStdout, "  When a few visitors have come by, get your first reports: gregale insight suggest --project %s%s\n",
			r.Project, insightEnvironmentArg(r.Environment))
	case waited:
		_, _ = fmt.Fprintf(osStdout, "No event yet. Check that the page is live on an allowed origin and that a Content-Security-Policy allows connect-src %s.\n", r.origin())
	default:
		_, _ = fmt.Fprintf(osStdout, "\nSee events arrive: gregale insight event %s --unit subject --project %s%s\n", insightSetupPageEvent, r.Project, insightEnvironmentArg(r.Environment))
	}
	return 0
}

// origin is the API origin the snippet calls.
func (r insightSetupReceipt) origin() string {
	_, rest, _ := strings.Cut(r.Snippet, `fetch("`)
	url, _, _ := strings.Cut(rest, "/v1/events")
	return url
}

func insightEnvironmentArg(environment string) string {
	if environment == "production" {
		return ""
	}
	return " --environment " + environment
}

// insightEventsSeen maps the event names of the last 7 days to when each was
// last seen.
func insightEventsSeen(ctx context.Context, client *Client, project, environment string) (map[string]time.Time, error) {
	catalog, err := insightEventCatalog(ctx, client, project, environment)
	seen := make(map[string]time.Time, len(catalog.Events))
	for _, e := range catalog.Events {
		seen[e.Name] = e.LastSeen
	}
	return seen, err
}

func insightEventCatalog(ctx context.Context, client *Client, project, environment string) (api.InsightEventCatalog, error) {
	var out api.InsightEventCatalog
	raw, err := client.GetProjectInsightEventCatalog(ctx, project, environment)
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("read event catalog: %w", err)
	}
	return out, nil
}

// waitInsightEvent returns the first event of the setup's names that is newer
// than what was there before, or nil when none came in time.
func waitInsightEvent(ctx context.Context, client *Client, r insightSetupReceipt, before map[string]time.Time, wait time.Duration) (*api.InsightEventName, error) {
	deadline := time.Now().Add(wait)
	for {
		catalog, err := insightEventCatalog(ctx, client, r.Project, r.Environment)
		if err != nil {
			return nil, err
		}
		for _, e := range catalog.Events {
			if slices.Contains(r.Events, e.Name) && e.LastSeen.After(before[e.Name]) {
				return &e, nil
			}
		}
		if !time.Now().Add(insightSetupPoll).Before(deadline) {
			return nil, nil
		}
		if err := sleepContext(ctx, insightSetupPoll); err != nil {
			return nil, err
		}
	}
}
