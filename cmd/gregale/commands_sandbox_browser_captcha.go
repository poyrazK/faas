package main

// `gregale sandbox browser captcha-channels` (ADR-20261202083459 §3): the
// notification channels that get a CAPTCHA alert when one of the account's
// sandbox browsers reaches one, beside the email to the account.

import (
	"context"
	"fmt"
	"os"

	"github.com/onebox-faas/faas/pkg/api"
)

const sandboxBrowserCaptchaUsage = "usage: gregale sandbox browser captcha-channels <list|set <channel>...|clear>"

func cmdSandboxBrowserCaptchaChannels(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, sandboxBrowserCaptchaUsage, "sandbox-browser")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var out api.SandboxBrowserChallengeChannelsView
	switch {
	case args[0] == subList && len(args) == 1:
		out, err = client.SandboxBrowserChallengeChannels(context.Background())
	case args[0] == "set" && len(args) > 1:
		out, err = client.SetSandboxBrowserChallengeChannels(context.Background(), args[1:])
	case args[0] == "clear" && len(args) == 1:
		out, err = client.SetSandboxBrowserChallengeChannels(context.Background(), nil)
	default:
		PrintUsage(os.Stderr, sandboxBrowserCaptchaUsage, "sandbox-browser")
		return 1
	}
	if err != nil {
		return printErr("Could not update CAPTCHA alert channels", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.Channels))
	}
	if len(out.Channels) == 0 {
		printEmptyResult("CAPTCHA alert channels", "CAPTCHA alerts go by email only; bind channels with gregale sandbox browser captcha-channels set <channel>", "")
		return 0
	}
	for _, ch := range out.Channels {
		_, _ = fmt.Fprintf(osStdout, "%-32s %s\n", ch.Name, ch.Kind)
	}
	return 0
}
