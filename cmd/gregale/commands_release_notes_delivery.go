package main

// ADR-20261229180000: send release notes when a release takes over.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const releaseNotesDeliveryUsage = "usage: gregale release notes-delivery [--app <slug>] [--notify CHANNEL,... | --webhooks | --off]"

// cmdDeploymentNotesDelivery shows or changes where an app's release notes are
// sent.
func cmdDeploymentNotesDelivery(args []string) int {
	fs := newFlagSet("deployment notes-delivery", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to linked project app)")
	notify := fs.String("notify", "", "comma-separated Slack or email channels that get the notes")
	webhooks := fs.Bool("webhooks", false, "send the notes only to webhooks that name "+api.ReleaseNotesReadyWebhookEvent)
	off := fs.Bool("off", false, "stop sending the notes")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	channels := splitCommaList(*notify)
	picked := 0
	for _, on := range []bool{len(channels) > 0, *webhooks, *off} {
		if on {
			picked++
		}
	}
	if picked > 1 || flagWasSet(fs, "notify") && len(channels) == 0 {
		PrintUsage(os.Stderr, releaseNotesDeliveryUsage, "deployment")
		return 1
	}
	slug, ok := approvalsApp(*app, releaseNotesDeliveryUsage)
	if !ok {
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	if *off {
		if err := client.DeleteReleaseNotesDelivery(ctx, slug); err != nil {
			return printErr("Could not turn off release notes delivery", err)
		}
	}
	var out api.ReleaseNotesDelivery
	if picked == 0 || *off {
		out, err = client.GetReleaseNotesDelivery(ctx, slug)
	} else {
		out, err = client.SetReleaseNotesDelivery(ctx, slug, api.SetReleaseNotesDeliveryRequest{NotifyChannels: append([]string{}, channels...)})
	}
	if err != nil {
		return printErr("Could not read or set release notes delivery", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	printReleaseNotesDelivery(out)
	return 0
}

func printReleaseNotesDelivery(d api.ReleaseNotesDelivery) {
	line := func(format string, args ...any) { _, _ = fmt.Fprintf(osStdout, format+"\n", args...) }
	if !d.Enabled {
		line("Release notes of %s are not sent anywhere.", d.App)
		return
	}
	var to []string
	for _, name := range d.NotifyChannels {
		to = append(to, terminalSafe(name))
	}
	if d.Webhooks > 0 {
		to = append(to, fmt.Sprintf("%d webhook(s)", d.Webhooks))
	}
	if len(to) == 0 {
		line("Release notes of %s are on, but no channel or webhook is left to get them. Name one with --notify.", d.App)
		return
	}
	line("When a release of %s takes over production, its notes go to %s.", d.App, strings.Join(to, ", "))
	last := d.Last
	if last == nil {
		return
	}
	release := last.DeploymentID
	if last.Revision > 0 {
		release = fmt.Sprintf("v%d", last.Revision)
	}
	switch {
	case last.State == api.ReleaseNotesDeliverySkipped:
		line("%s was skipped.", release)
	case last.State != api.ReleaseNotesDeliverySent || last.SentAt == nil:
		line("%s is being sent.", release)
	case last.ChannelState == "failed":
		line("%s did not reach a channel: %s", release, terminalSafe(last.ChannelError))
	default:
		line("%s was sent at %s.", release, last.SentAt.Format(time.RFC3339))
	}
}
