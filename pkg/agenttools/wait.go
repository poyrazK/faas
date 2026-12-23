package agenttools

import "github.com/onebox-faas/faas/pkg/api"

// Sleep is gregale_sleep: the thread wakes later with the call's result.
func Sleep() Tool {
	return Tool{
		Name: NameSleep,
		Description: "Wake this thread later, after a number of seconds or at a time, at most 30 days ahead. " +
			"The wake-up arrives as this tool's result. Nothing runs while the thread sleeps.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"seconds": map[string]any{"type": "number", "minimum": 1, "maximum": api.AgentSleepMaxSeconds, "description": "Seconds to sleep"},
				"until":   map[string]any{"type": "string", "format": "date-time", "description": "RFC 3339 time to wake at, instead of seconds"},
				"reason":  map[string]any{"type": "string", "description": "Why the thread sleeps"},
			},
			"additionalProperties": false,
		},
		DisplayScript: `if args.until != () { "Sleeping until " + args.until } else { "Sleeping " + args.seconds + "s" }`,
		Class:         ClassWait,
		Limits:        []string{"AgentSleepMaxSeconds"},
	}
}

// GitHubPullRequestActions are the pull_request actions githubd forwards
// (api.GitHubPullRequestEventAction), in a stable order.
var GitHubPullRequestActions = []string{"opened", "reopened", "synchronize", "ready_for_review", "closed"}

// GitHubSubscribe is gregale_github_subscribe: the thread gets a
// repository's pull request events as they happen.
func GitHubSubscribe() Tool {
	return Tool{
		Name: NameGitHubSubscribe,
		Description: "Subscribe this thread to a GitHub repository's pull request events, for at most 30 days. " +
			"Each event arrives later as a subscription event of this call, with the pull request's number, title, state, refs and URL. " +
			"The repository must be in one of the account's GitHub installations. The invocation needs the app's credential.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"repository": map[string]any{"type": "string", "description": "The repository, as owner/name"},
				"events": map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": GitHubPullRequestActions},
					"description": "The pull_request actions to receive; all of them when omitted"},
				"until": map[string]any{"type": "string", "format": "date-time", "description": "RFC 3339 time the subscription ends; 30 days ahead when omitted"},
			},
			"required":             []string{"repository"},
			"additionalProperties": false,
		},
		DisplayScript: `"Watching " + args.repository`,
		Class:         ClassWait,
		Limits:        []string{"AgentGitHubSubscriptionMaxSeconds", "AgentGitHubSubscriptionsPerEndpoint"},
	}
}
