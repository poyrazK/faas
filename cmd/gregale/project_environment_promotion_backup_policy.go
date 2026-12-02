package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdProjectsEnvironmentBackupPolicy(args []string) int {
	const usage = "usage: gregale environment backup-policy <project> <environment> [--max-age DURATION|off] [--warn-before DURATION|off]"
	fs := newFlagSet("environment backup-policy", flag.ContinueOnError)
	maxAge := fs.String("max-age", "", "maximum verified portable backup capture age, or off")
	warnBefore := fs.String("warn-before", "", "email the current verified owner before backup evidence expires, or off")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 2 ||
		!api.ValidProjectSlug(fs.Arg(0)) || !api.ValidProjectEnvironmentSlug(fs.Arg(1)) {
		PrintUsage(os.Stderr, usage, "projects environments backup-policy")
		return 1
	}
	var request api.UpdateProjectEnvironmentRequest
	var invalidFlag string
	var parseErr error
	fs.Visit(func(f *flag.Flag) {
		if invalidFlag != "" {
			return
		}
		var seconds *int64
		switch f.Name {
		case "max-age":
			seconds, parseErr = promotionBackupPolicyDuration(*maxAge)
			request.PromotionBackupMaxAgeSeconds = seconds
		case "warn-before":
			seconds, parseErr = promotionBackupPolicyDuration(*warnBefore)
			request.PromotionBackupWarnBeforeSeconds = seconds
		}
		if parseErr != nil {
			invalidFlag = f.Name
		}
	})
	if invalidFlag != "" {
		return printErr("Invalid --"+invalidFlag, parseErr)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	var environment api.ProjectEnvironmentResponse
	if request.PromotionBackupMaxAgeSeconds == nil && request.PromotionBackupWarnBeforeSeconds == nil {
		environment, err = client.GetProjectEnvironment(ctx, fs.Arg(0), fs.Arg(1))
	} else {
		environment, err = client.UpdateProjectEnvironment(ctx, fs.Arg(0), fs.Arg(1), request)
	}
	if err != nil {
		return printErr("Could not read or update the promotion backup policy", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(environment))
	}
	if environment.PromotionBackupPolicy == nil || environment.PromotionBackupPolicy.MaxAgeSeconds == 0 {
		_, _ = fmt.Fprintf(osStdout, "%s/%s promotion backup policy is off\n", fs.Arg(0), fs.Arg(1))
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "%s/%s requires a verified portable backup captured within %s (policy revision %d)\n",
		fs.Arg(0), fs.Arg(1), time.Duration(environment.PromotionBackupPolicy.MaxAgeSeconds)*time.Second, environment.PromotionBackupPolicy.Revision)
	if seconds := environment.PromotionBackupWarnBeforeSeconds; seconds > 0 {
		_, _ = fmt.Fprintf(osStdout, "  Email warning %s before backup evidence expires\n", time.Duration(seconds)*time.Second)
	}
	return 0
}

func promotionBackupPolicyDuration(value string) (*int64, error) {
	var seconds int64
	if value == "off" {
		return &seconds, nil
	}
	duration, err := api.ParseManagedPostgresRestoreDrillMaxAge(value)
	if err != nil {
		return nil, err
	}
	if duration%time.Second != 0 {
		return nil, errors.New("the policy duration must be a whole number of seconds")
	}
	seconds = int64(duration / time.Second)
	return &seconds, nil
}
