package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/onebox-faas/faas/pkg/api"
)

// `gregale data-api search drain NAME --every DURATION|off` sets the drain
// schedule that wakes a parked Data API to embed rows queued while it slept
// (ADR-20261129170000 amendment 1). It is the change hooks drain cron: one
// platform cron per app serves both.

const dataAPISearchDrainUsage = "usage: gregale data-api search drain NAME --every DURATION|off"

type dataAPISearchDrainReceipt struct {
	App        string `json:"app"`
	DrainEvery string `json:"drain_every,omitempty"`
	// ChangeHooks is true when change hooks are on and share the schedule.
	ChangeHooks bool `json:"change_hooks"`
}

func cmdDataAPISearchDrain(args []string) int {
	fs := newFlagSet("data-api search drain", flag.ContinueOnError)
	every := fs.String("every", "", "wake a parked API this often to embed queued rows (e.g. 10m), or off")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || !api.ValidAppSlug(fs.Arg(0)) || *every == "" {
		PrintUsage(os.Stderr, dataAPISearchDrainUsage, "data-api")
		return 1
	}
	schedule, err := dataAPISearchDrainSchedule(*every)
	if err != nil {
		return printErr("Invalid --every", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	receipt, err := setDataAPISearchDrain(context.Background(), client, fs.Arg(0), schedule, *every)
	if err != nil {
		return printErr("Could not set the drain schedule", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	_, _ = fmt.Fprint(osStdout, dataAPISearchDrainText(receipt))
	return 0
}

// dataAPISearchDrainSchedule maps DURATION|off to a cron schedule ("" = off).
func dataAPISearchDrainSchedule(every string) (string, error) {
	if every == "off" {
		return "", nil
	}
	schedule, err := dataAPIDrainSchedule(every)
	if err != nil {
		return "", errors.New("--every must be 1m to 30m dividing an hour, 1h to 12h dividing a day, 24h, or off")
	}
	return schedule, nil
}

// setDataAPISearchDrain stores (or with "" removes) the app's drain cron.
// Change hooks that are on keep their schedule: turning it off goes through
// `data-api hooks enable --drain-every off`, which says what hooks lose.
func setDataAPISearchDrain(ctx context.Context, client *api.Client, slug, schedule, every string) (dataAPISearchDrainReceipt, error) {
	receipt := dataAPISearchDrainReceipt{App: slug}
	app, err := client.GetApp(ctx, slug)
	if err != nil {
		return receipt, err
	}
	secrets, err := client.ListSecretsWithScope(ctx, slug, api.DefaultEnvScope)
	if err != nil {
		return receipt, err
	}
	for _, secret := range secrets.Secrets {
		if secret.Key == dataAPIChangeEventsURLKey && (secret.Scope == "" || secret.Scope == api.DefaultEnvScope) {
			receipt.ChangeHooks = true
		}
	}
	if schedule == "" && receipt.ChangeHooks {
		return receipt, fmt.Errorf("change hooks use this schedule too; to stop it, run gregale data-api hooks enable %s --drain-every off", slug)
	}
	if err := setDataAPIDrainSchedule(ctx, client, slug, app.ID, schedule); err != nil {
		return receipt, err
	}
	if schedule != "" {
		receipt.DrainEvery = every
	}
	return receipt, nil
}

func dataAPISearchDrainText(r dataAPISearchDrainReceipt) string {
	if r.DrainEvery == "" {
		return fmt.Sprintf("Drain schedule off for %s; queued rows are embedded while the API is awake.\n", r.App)
	}
	text := fmt.Sprintf("%s wakes every %s while parked to embed queued rows (at most 45 s and the usual row rate per wake). Each wake is billed run time and counts as one of the app's crons.\n", r.App, r.DrainEvery)
	if r.ChangeHooks {
		text += "Change hooks share this schedule and publish on the same wakes.\n"
	}
	return text
}
