package main

// `gregale agent knowledge import` (dispatched as `web-agents knowledge
// import`; ADR-20261223163000 decision 8): the public pages of a website become
// text files the agent searches.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/onebox-faas/faas/pkg/sitelearn"
)

const (
	webAgentKnowledgeUsage = "usage: gregale agent knowledge import [<url>] [--path DIR] [--max-pages N]"
	webAgentDefaultName    = "Assistant"
)

// readWebAgentSite is replaced in tests, which must not reach real sites.
var readWebAgentSite = sitelearn.Read

// webAgentPages is where the starter looks for pages to search.
func webAgentPages(dir string) string { return filepath.Join(dir, "knowledge", "site") }

// webAgentImport is one site's entry in the --json output.
type webAgentImport struct {
	URL   string `json:"url"`
	Pages int    `json:"pages"`
	sitelearn.Changes
	Failed []webAgentPageFailure `json:"failed"`
	// More reports that the site has pages beyond --max-pages.
	More bool `json:"more"`
}

type webAgentPageFailure struct {
	URL    string `json:"url"`
	Reason string `json:"reason"`
}

func cmdWebAgentKnowledge(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, webAgentKnowledgeUsage, "web-agents")
		return 1
	}
	if args[0] != "import" {
		parent, _ := lookupCliCommand("web-agents")
		return printUnknownSubcommand(os.Stderr, "web-agents knowledge", parent, args[0])
	}
	fs := newFlagSet("web-agents knowledge import", flag.ContinueOnError)
	dir := fs.String("path", ".", "the agent's directory")
	maxPages := fs.Int("max-pages", sitelearn.DefaultMaxPages, "how many pages to read from a site")
	if err := parseInterspersed(fs, args[1:]); err != nil || fs.NArg() > 1 || *maxPages < 1 || *maxPages > sitelearn.MaxPages {
		return printErr("Invalid agent knowledge import arguments", fmt.Errorf("%s (N is 1 to %d)", webAgentKnowledgeUsage, sitelearn.MaxPages))
	}
	if !webAgentProject(*dir) {
		return printErr("No agent here", fmt.Errorf("%s was not made by gregale agent create; name its directory with --path", *dir))
	}
	if _, err := os.Stat(filepath.Join(*dir, "search.js")); err != nil {
		return printErr("This agent cannot search pages yet", errors.New("bring its files up to date first: gregale agent update"))
	}
	sites, _, err := sitelearn.Sources(webAgentPages(*dir))
	if err != nil {
		return printErr("Could not read the pages imported earlier", err)
	}
	if fs.NArg() == 1 {
		sites = []string{fs.Arg(0)}
	}
	if len(sites) == 0 {
		return printErr("No site to read", errors.New("name one: gregale agent knowledge import https://www.example.com"))
	}
	return importWebAgentSites(*dir, sites, *maxPages)
}

func importWebAgentSites(dir string, sites []string, maxPages int) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	results := []webAgentImport{}
	for _, address := range sites {
		result, _, err := learnWebAgentSite(ctx, dir, address, maxPages)
		if err != nil {
			return printErr("Could not read "+address, err)
		}
		results = append(results, *result)
		if !jsonOutput {
			result.print()
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"path": dir, "sites": results}))
	}
	_, _ = fmt.Fprintln(osStdout, "\nLook the pages over in knowledge/site/, then deploy the agent from its directory:\n  gregale deploy --rollout immediate")
	return 0
}

// learnWebAgentSite reads one site into the agent's directory. Nothing is
// written when the site cannot be read.
func learnWebAgentSite(ctx context.Context, dir, address string, maxPages int) (*webAgentImport, *sitelearn.Site, error) {
	source := webAgentSource(address)
	_, known, err := sitelearn.Sources(webAgentPages(dir))
	if err != nil {
		return nil, nil, err
	}
	if !jsonOutput {
		_, _ = fmt.Fprintf(osStderr, "Reading %s ...\n", source)
	}
	site, err := readWebAgentSite(ctx, source, sitelearn.Options{MaxPages: maxPages, Known: known[source]})
	if err != nil {
		return nil, nil, err
	}
	changes, err := sitelearn.Save(webAgentPages(dir), source, site)
	if err != nil {
		return nil, nil, fmt.Errorf("write the pages: %w", err)
	}
	result := &webAgentImport{URL: source, Pages: len(site.Pages), Changes: changes, More: site.More, Failed: []webAgentPageFailure{}}
	for _, failure := range site.Failed {
		result.Failed = append(result.Failed, webAgentPageFailure(failure))
	}
	return result, site, nil
}

// webAgentSource spells an address the same way each time, so a refresh finds
// the pages an earlier run wrote.
func webAgentSource(address string) string {
	raw := strings.TrimSpace(address)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return address // Read says what is wrong with it
	}
	u.Host, u.RawQuery, u.Fragment = strings.ToLower(u.Host), "", ""
	return strings.TrimSuffix(u.String(), "/")
}

func (r *webAgentImport) print() {
	out := osStdout
	PrintOK(out, "Read %d pages of %s", r.Pages, r.URL)
	for _, line := range []struct {
		title string
		files []string
	}{{"New", r.Added}, {"Changed", r.Updated}, {"Gone from the site, removed", r.Removed}, {"Kept as you left them", r.Kept}} {
		if len(line.files) > 0 {
			_, _ = fmt.Fprintf(out, "%s: %s\n", line.title, shortList(line.files, 5))
		}
	}
	if len(r.Failed) > 0 {
		_, _ = fmt.Fprintf(out, "%d pages did not load, such as %s: %s\n", len(r.Failed), r.Failed[0].URL, r.Failed[0].Reason)
	}
	if r.More {
		_, _ = fmt.Fprintln(out, "There are more pages. Read them with --max-pages, or give the URL of the section that matters.")
	}
}

func shortList(items []string, limit int) string {
	if len(items) <= limit {
		return strings.Join(items, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(items[:limit], ", "), len(items)-limit)
}

// learnFirstSite reads the first public --site when `agent create` writes a
// new agent, and takes the site's name and color. An agent works without it,
// so a site that cannot be read is a warning.
func (p *webAgentPlan) learnFirstSite(ctx context.Context) {
	if !p.learn || p.stopLearning() {
		return
	}
	for _, address := range p.sites {
		if !publicSite(address) {
			continue
		}
		result, site, err := learnWebAgentSite(ctx, p.dir, address, sitelearn.DefaultMaxPages)
		if err == nil {
			err = p.takeLook(site)
		}
		if err != nil {
			if !jsonOutput {
				PrintWarn(osStderr, "Your agent does not know your site yet: %v", err)
				_, _ = fmt.Fprintln(osStderr, "Put what it should know in knowledge/, or try again later in its directory: gregale agent knowledge import "+address)
			}
			p.learnError = err.Error()
			return
		}
		p.learned = result
		return
	}
}

// stopLearning reports an agent that has read a site before; a rerun of
// `agent create` leaves its pages alone.
func (p *webAgentPlan) stopLearning() bool {
	sources, _, err := sitelearn.Sources(webAgentPages(p.dir))
	return err != nil || len(sources) > 0
}

// takeLook names and colors an agent that still has the starter's looks.
func (p *webAgentPlan) takeLook(site *sitelearn.Site) error {
	return editWebAgentConfig(filepath.Join(p.dir, "agent.json"), func(config map[string]any) bool {
		changed := false
		if config["name"] == webAgentDefaultName && site.Name != "" {
			config["name"], changed = site.Name, true
		}
		if config["color"] == nil && site.Color != "" {
			config["color"], changed = site.Color, true
		}
		return changed
	})
}

// publicSite tells a site on the internet from one on this machine or network.
func publicSite(address string) bool {
	u, err := url.Parse(address)
	if err != nil {
		return false
	}
	host := strings.TrimSuffix(u.Hostname(), ".")
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.IsGlobalUnicast() && !addr.IsPrivate()
	}
	_, top, ok := strings.Cut(host, ".")
	for _, local := range []string{"localhost", "local", "test", "internal", "example"} {
		if top == local || strings.HasSuffix(top, "."+local) {
			return false
		}
	}
	return ok
}
