package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/preflight"
)

type supabaseSourceReport struct {
	SchemaVersion int                    `json:"schema_version"`
	Verification  string                 `json:"verification"`
	Findings      []api.PreflightFinding `json:"findings"`
	NextStep      string                 `json:"next_step"`
}

func cmdDeployCheckSupabase(args []string) int {
	flags := newFlagSet("deploy check --supabase", flag.ContinueOnError)
	scan := flags.Bool("supabase", false, "inspect a local source tree without deploying")
	path := flags.String("path", ".", "local source directory")
	previewURL := flags.String("preview-url", "", "Gregale PR preview origin for the /my-notes fixture")
	stagingRef := flags.String("staging-ref", "", "disposable Supabase project reference expected in the test-user tokens")
	if flags.Parse(args) != nil || !*scan || flags.NArg() != 0 {
		PrintUsage(osStderr, "usage: gregale deploy check --supabase [--path DIR | --preview-url URL --staging-ref REF] [--json]", "deploy")
		return 1
	}
	if *previewURL != "" {
		if flagSetWasSet(flags)["path"] {
			return printErr("Invalid verification input", errors.New("--path cannot be combined with --preview-url"))
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		transport := &http.Transport{ForceAttemptHTTP2: true}
		defer transport.CloseIdleConnections()
		report, err := checkSupabasePreview(ctx, &http.Client{Transport: transport, Timeout: 10 * time.Second}, supabasePreviewInput{
			origin: *previewURL, stagingRef: *stagingRef,
			tokenA: os.Getenv("GREGALE_SUPABASE_TEST_TOKEN_A"), tokenB: os.Getenv("GREGALE_SUPABASE_TEST_TOKEN_B"),
		})
		if err != nil {
			return printErr("Supabase preview not verified", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(report))
		}
		fmt.Fprintf(osStdout, "Verified %s: anonymous access denied; user A and user B each saw only their own fixture row.\n", report.PreviewHost)
		return 0
	}
	if *stagingRef != "" {
		return printErr("Invalid verification input", errors.New("--staging-ref requires --preview-url"))
	}
	info, err := os.Stat(*path)
	if err != nil || !info.IsDir() {
		return printErr("Cannot inspect Supabase source", errors.New("select a readable local directory"))
	}
	root, err := os.Open(*path)
	if err != nil {
		return printErr("Cannot inspect Supabase source", errors.New("select a readable local directory"))
	}
	_ = root.Close()
	findings := preflight.InspectSupabase(os.DirFS(*path))
	if findings == nil {
		findings = []api.PreflightFinding{}
	}
	report := supabaseSourceReport{
		SchemaVersion: 1,
		Verification:  "source_only",
		Findings:      findings,
		NextStep:      "Keep the Supabase project. Deploy one workload to a preview and verify two test users before changing production traffic.",
	}
	if jsonOutput {
		return jsonOut(writeJSON(report))
	}
	if len(findings) == 0 {
		fmt.Fprintln(osStdout, "No Supabase signals found in the scanned source. Environment and runtime configuration were not checked.")
		return 0
	}
	fmt.Fprintln(osStdout, "Supabase connection plan (source only)")
	for _, finding := range findings {
		fmt.Fprintf(osStdout, "  %s: %s\n", finding.Title, finding.Remedy)
	}
	fmt.Fprintln(osStdout, report.NextStep)
	return 0
}
