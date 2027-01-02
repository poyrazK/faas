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
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/flags"
)

const (
	insightSetupPageEvent = "page_viewed"
	insightSetupKeyName   = "website"
	insightSetupWait      = 10 * time.Minute
)

// insightSetupPageProperties are what a page view carries: its path, and on
// arrival from another site or a campaign link, where from.
func insightSetupPageProperties() []string {
	return []string{"path", "referrer", "utm_source", "utm_medium", "utm_campaign"}
}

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
	if err := checkInsightSetup(&f); err != nil {
		return printErr("Analytics setup not started", err)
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

// checkInsightSetup refuses what the API would refuse, before anything is
// created, and normalizes the origins as the API stores them.
func checkInsightSetup(f *insightSetupFlags) error {
	if len(f.origins) > api.AnalyticsIngestKeyOriginsMax {
		return fmt.Errorf("a browser key takes at most %d origins", api.AnalyticsIngestKeyOriginsMax)
	}
	for i, raw := range f.origins {
		origin, err := api.NormalizeWebOrigin(raw)
		if err != nil {
			return fmt.Errorf("origin: %w", err)
		}
		f.origins[i] = origin
	}
	if !flags.ValidEventName(*f.keyName) {
		return fmt.Errorf("key name %q must start with a lowercase letter, then up to 63 of a-z 0-9 _ . -", *f.keyName)
	}
	_, _, err := insights.EventNames(insightSetupNames(*f))
	return err
}

func insightSetupNames(f insightSetupFlags) api.RegisterInsightEventNamesRequest {
	return api.RegisterInsightEventNamesRequest{Events: append([]string{insightSetupPageEvent}, f.events...),
		Properties: append(insightSetupPageProperties(), f.properties...)}
}

func runInsightSetup(ctx context.Context, client *Client, f insightSetupFlags) int {
	receipt, before, err := insightSetup(ctx, client, f)
	if err != nil {
		code := printErr("Analytics setup failed", err)
		if receipt.ProjectCreated {
			insightSetupNote("Project %s was created and is empty. Run setup again, or delete it: gregale project rm %s --yes", receipt.Project, receipt.Project)
		}
		return code
	}
	if !jsonOutput {
		printInsightSetup(receipt)
	}
	if *f.wait > 0 {
		if !jsonOutput {
			_, _ = fmt.Fprintf(osStdout, "\nWaiting up to %s for the first event (Ctrl-C stops waiting; the setup stays)...\n", *f.wait)
		}
		receipt.FirstEvent, err = waitInsightEvent(ctx, client, receipt, before, *f.wait)
	}
	// The key's text is shown only once, so a failed wait still prints it.
	if jsonOutput {
		if code := jsonOut(writeJSON(receipt)); code != 0 {
			return code
		}
	}
	if err != nil {
		code := printErr("Could not check for events", err)
		insightSetupNote("The setup is complete; only the wait for the first event failed.")
		return code
	}
	if jsonOutput {
		return 0
	}
	return printInsightSetupResult(receipt, *f.wait > 0)
}

// insightSetupNote adds to an error what the setup already did. printErr
// shows an API refusal in the API's words alone. JSON errors stay one document.
func insightSetupNote(format string, args ...any) {
	if !jsonOutput {
		_, _ = fmt.Fprintf(osStderr, "  "+format+"\n", args...)
	}
}

// insightSetup also returns the events seen before the page script exists.
// The key comes last: nothing that can fail follows it.
func insightSetup(ctx context.Context, client *Client, f insightSetupFlags) (insightSetupReceipt, map[string]time.Time, error) {
	receipt := insightSetupReceipt{Project: *f.project, Environment: *f.environment}
	if _, err := client.GetProject(ctx, receipt.Project); isNotFound(err) {
		if receipt.Environment != "production" {
			return receipt, nil, fmt.Errorf("project %s does not exist, and a new project has only the production environment; leave --environment out", receipt.Project)
		}
		if _, err := client.CreateProject(ctx, api.CreateProjectRequest{Slug: receipt.Project}); err != nil {
			return receipt, nil, fmt.Errorf("create project %s: %w", receipt.Project, err)
		}
		receipt.ProjectCreated = true
	} else if err != nil {
		return receipt, nil, fmt.Errorf("read project %s: %w", receipt.Project, err)
	}
	names, err := client.RegisterProjectInsightEventNames(ctx, receipt.Project, receipt.Environment, insightSetupNames(f))
	if err != nil {
		return receipt, nil, fmt.Errorf("register event names: %w", err)
	}
	receipt.Events, receipt.Properties = names.Events, names.Properties
	before, err := insightEventsSeen(ctx, client, receipt.Project, receipt.Environment)
	if err != nil {
		return receipt, nil, fmt.Errorf("read events: %w", err)
	}
	if receipt.Key, receipt.KeyReused, err = insightSetupKey(ctx, client, f); err != nil {
		return receipt, nil, err
	}
	receipt.Snippet = insightSnippet(client.BaseURL(), receipt.Key)
	return receipt, before, nil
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
			if !slices.Contains(k.AllowedOrigins, origin) {
				return k, false, fmt.Errorf("browser key %s allows %s, not %s; pass --key-name NAME for a second key, or delete this one first: gregale insight key delete %s --project %s%s",
					k.Name, strings.Join(k.AllowedOrigins, ", "), origin, k.ID, *f.project, insightEnvironmentArg(*f.environment))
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
// The visitor id is random and stays in the page's storage; no cookies. It
// sends no time: an event goes out at once, and a device with a wrong clock
// would have its events refused.
func insightSnippet(baseURL string, key api.AnalyticsIngestKey) string {
	text := key.Key
	if text == "" {
		text = key.KeyPrefix + "_YOUR_KEY"
	}
	return strings.NewReplacer("{{URL}}", strings.TrimSuffix(baseURL, "/")+"/v1/events", "{{KEY}}", text,
		"{{EVENT}}", insightSetupPageEvent).Replace(`<script>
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
        body: JSON.stringify({ events: [{ name: name, subject: id, properties: properties || {} }] })
      }).catch(function () {});
    };
  })("{{KEY}}");
  (function () {
    var view = { path: location.pathname }, query = new URLSearchParams(location.search);
    var load = performance.getEntriesByType && performance.getEntriesByType("navigation")[0];
    // A reload or the back button is not a new arrival.
    if (!load || (load.type !== "reload" && load.type !== "back_forward")) {
      try {
        var from = new URL(document.referrer).host;
        if (from && from.replace(/^www\./, "") !== location.host.replace(/^www\./, "")) view.referrer = from;
      } catch (e) {}
      ["utm_source", "utm_medium", "utm_campaign"].forEach(function (tag) {
        var value = (query.get(tag) || "").trim();
        if (value && !/@|%(25)*40/i.test(value)) view[tag] = value.slice(0, 64);
      });
    }
    gregaleVisit("{{EVENT}}", view);
  })();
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
