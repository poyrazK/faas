package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdPostgresBackupCheck(args []string) int {
	const command = "postgres backup check"
	fs := newFlagSet(command, flag.ContinueOnError)
	maxAgeArg := fs.String("max-age", "", "maximum age of the archive's original capture")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || *maxAgeArg == "" {
		PrintUsage(os.Stderr, "usage: gregale "+command+" DATABASE --max-age DURATION", "postgres")
		return 1
	}
	maxAge, err := api.ParseManagedPostgresRestoreDrillMaxAge(*maxAgeArg)
	if err != nil {
		return printErr("Invalid backup age limit", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	org := client.ProjectOrganization()
	id, err := postgresDatabaseIDInOrganization(ctx, client, org, fs.Arg(0))
	if err != nil {
		return printErr("Could not find managed PostgreSQL database", err)
	}
	check, err := client.GetManagedPostgresBackupCheck(ctx, org, id, maxAge)
	if err != nil {
		return printErr("Could not check portable backup freshness", err)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(check)); code != 0 {
			return code
		}
	} else {
		renderPostgresBackupCheck(fs.Arg(0), maxAge, check)
	}
	if !check.Passed {
		return 1
	}
	return 0
}

func renderPostgresBackupCheck(database string, maxAge time.Duration, check api.ManagedPostgresBackupCheck) {
	_, _ = fmt.Fprintf(osStdout, "Portable backup check for %s — %s (%s)\n  %s\n", database, check.Status, check.Code, check.Detail)
	renderPostgresBackupCheckEvidence("  ", maxAge, check)
}

func renderPostgresBackupCheckEvidence(indent string, maxAge time.Duration, check api.ManagedPostgresBackupCheck) {
	if check.LatestArchiveID != "" {
		_, _ = fmt.Fprintf(osStdout, "%sLatest archive %s\n", indent, check.LatestArchiveID)
	}
	if check.CapturedAt != nil && check.CheckedAt != nil {
		_, _ = fmt.Fprintf(osStdout, "%sCaptured at %s\n%sSQL checked at %s\n",
			indent, check.CapturedAt.UTC().Format(time.RFC3339), indent, check.CheckedAt.UTC().Format(time.RFC3339))
		_, _ = fmt.Fprintf(osStdout, "%sArchive age %s (limit %s)\n",
			indent, check.EvaluatedAt.Sub(*check.CapturedAt).Round(time.Millisecond), maxAge)
	}
	if prior := check.LastPassed; prior != nil && prior.ArchiveID != check.LatestArchiveID {
		_, _ = fmt.Fprintf(osStdout, "%sLast verified archive %s (run %s)\n", indent, prior.ArchiveID, prior.RunID)
	}
	if check.Action != nil {
		_, _ = fmt.Fprintln(osStdout, indent+strings.Join(check.Action.CommandArgs, " "))
	}
}
