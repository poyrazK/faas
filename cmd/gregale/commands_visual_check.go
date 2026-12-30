package main

// ADR-20261229210000: visual checks of releases.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const visualCheckUsage = "usage: gregale release visual-check [--app <slug>] [--pages /,/pricing [--width <pixels>] [--allow-difference <percent>] [--hold] | --off]"

// cmdDeploymentVisualCheck shows or changes what is checked when an app is
// released.
func cmdDeploymentVisualCheck(args []string) int {
	fs := newFlagSet("deployment visual-check", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to linked project app)")
	pages := fs.String("pages", "", "pages to compare, separated by commas, such as /,/pricing")
	width := fs.Int("width", 0, "browser width in pixels")
	allow := fs.String("allow-difference", "", "percent of a page that may differ before it counts as changed")
	hold := fs.Bool("hold", false, "keep a changed release in its first canary stage until someone accepts it")
	off := fs.Bool("off", false, "turn the check off")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	change := *width != 0 || *allow != "" || *hold
	if fs.NArg() != 0 || *off && (change || *pages != "") || change && *pages == "" {
		PrintUsage(os.Stderr, visualCheckUsage, "deployment")
		return 1
	}
	slug, ok := approvalsApp(*app, visualCheckUsage)
	if !ok {
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	switch {
	case *off:
		if err := client.DeleteVisualCheckSettings(ctx, slug); err != nil {
			return printErr("Could not turn the visual check off", err)
		}
	case *pages != "":
		req := api.SetVisualCheckRequest{Paths: splitCommaList(*pages), Width: *width, Hold: *hold}
		if *allow != "" {
			percent, err := strconv.ParseFloat(strings.TrimSuffix(*allow, "%"), 64)
			if err != nil {
				return printErr("--allow-difference must be a percentage, such as 0.5", err)
			}
			req.MaxDifferencePercent = &percent
		}
		if _, err := client.SetVisualCheckSettings(ctx, slug, req); err != nil {
			return printErr("Could not save the visual check", err)
		}
	}
	settings, err := client.GetVisualCheckSettings(ctx, slug)
	if err != nil {
		return printErr("Could not read the visual check", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(settings))
	}
	printVisualCheckSettings(settings)
	return 0
}

func printVisualCheckSettings(s api.VisualCheckSettings) {
	if !s.Enabled {
		_, _ = fmt.Fprintf(osStdout, "%s: releases are not checked. Turn it on with `gregale release visual-check --app %s --pages /`.\n", s.App, s.App)
		return
	}
	then := "A changed release goes on; `gregale release visual` shows what changed."
	if s.Hold {
		then = fmt.Sprintf("A changed release waits in its first canary stage until someone accepts it, for up to %d hours.", api.VisualCheckHoldHours)
	}
	_, _ = fmt.Fprintf(osStdout, "%s: each release's %s compared at %d pixels wide. A page counts as changed when more than %s of it differs.\n%s\n",
		s.App, pageList(s.Paths), s.Width, visualPercent(s.MaxDifferencePercent), then)
}

func pageList(paths []string) string {
	if len(paths) == 1 {
		return terminalSafe(paths[0]) + " is"
	}
	return terminalSafe(strings.Join(paths, ", ")) + " are"
}

func visualPercent(p float64) string { return strconv.FormatFloat(p, 'f', -1, 64) + "%" }

// cmdDeploymentVisual shows, saves or accepts one release's visual check.
func cmdDeploymentVisual(args []string) int {
	fs := newFlagSet("deployment visual", flag.ContinueOnError)
	app := fs.String("app", "", "app slug, to resolve vN revisions (defaults to linked project app)")
	save := fs.String("save", "", "folder to save the pictures in")
	accept := fs.Bool("accept", false, "accept the changes, so a held release goes on")
	comment := fs.String("comment", "", "with --accept, why")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || *comment != "" && !*accept {
		PrintUsage(os.Stderr, "usage: gregale release visual <id|vN> [--app <slug>] [--save <folder>] [--accept [--comment <text>]]", "deployment")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	id, err := resolveDeploymentArg(ctx, client, *app, fs.Arg(0))
	if err != nil {
		return printErr("Could not resolve the deployment", err)
	}
	check, err := client.GetVisualCheck(ctx, id)
	if err != nil {
		return printErr("Could not read the visual check", err)
	}
	if *save != "" {
		if err := saveVisualPictures(ctx, client, check, *save); err != nil {
			return printErr("Could not save the pictures", err)
		}
	}
	if *accept {
		if check, err = client.AcceptVisualCheck(ctx, id, api.AcceptVisualCheckRequest{Comment: *comment}); err != nil {
			return printErr("Could not accept the release", err)
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(check))
	}
	printVisualCheck(check, fs.Arg(0))
	return 0
}

// saveVisualPictures writes each picture as <page>-<picture>.jpg.
func saveVisualPictures(ctx context.Context, client *api.Client, check api.VisualCheck, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	saved := 0
	for i, p := range check.Pages {
		for _, picture := range p.Pictures {
			raw, err := client.GetVisualCheckPicture(ctx, check.DeploymentID, i+1, picture)
			if err != nil {
				return err
			}
			// The name comes from the server; keep it inside dir.
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d-%s.jpg", i+1, filepath.Base(picture))), raw, 0o644); err != nil {
				return err
			}
			saved++
		}
	}
	_, _ = fmt.Fprintf(os.Stderr, "Saved %d pictures in %s\n", saved, dir)
	return nil
}

func printVisualCheck(c api.VisualCheck, release string) {
	summary := map[string]string{
		api.VisualCheckPending:   "The pages are still being compared.",
		api.VisualCheckFirst:     "The first pictures of these pages; there was nothing to compare them with.",
		api.VisualCheckUnchanged: "Looks the same as the release before it.",
		api.VisualCheckChanged:   "Looks different from the release before it.",
		api.VisualCheckFailed:    "The pages could not be compared.",
	}[c.State]
	_, _ = fmt.Fprintf(osStdout, "%s %s: %s\n", c.App, terminalSafe(release), summary)
	if c.Detail != "" {
		_, _ = fmt.Fprintln(osStdout, terminalSafe(c.Detail))
	}
	if len(c.Pages) > 0 {
		_, _ = fmt.Fprintln(osStdout)
		w := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(w, "PAGE\tRESULT\tDIFFERS\tNOTE")
		for _, p := range c.Pages {
			differs := "-"
			if p.ChangedPercent != nil {
				differs = strconv.FormatFloat(*p.ChangedPercent, 'f', 2, 64) + "%"
			}
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", terminalSafe(p.Path), p.State, differs, terminalSafe(p.Note))
		}
		_ = w.Flush()
	}
	switch {
	case c.AcceptedAt != nil:
		_, _ = fmt.Fprintf(osStdout, "\nAccepted by %s on %s. %s\n", terminalSafe(c.AcceptedBy), c.AcceptedAt.UTC().Format(time.DateOnly), terminalSafe(c.AcceptComment))
	case c.Holding && c.State != api.VisualCheckPending:
		_, _ = fmt.Fprintf(osStdout, "\nThe rollout waits. Look with `gregale release visual %s --save pictures`, then accept with --accept, or abort the rollout.\n", terminalSafe(release))
	case c.Holding:
		_, _ = fmt.Fprintln(osStdout, "\nThe rollout waits for the result.")
	}
}
