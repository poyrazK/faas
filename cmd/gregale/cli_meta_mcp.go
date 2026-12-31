package main

func mcpCLICommand() cliCommand {
	remote := []cliFlag{
		{Name: "url", Short: "full MCP endpoint URL", Value: "URL"},
		{Name: "app", Short: "resolve a Gregale app's public endpoint", Value: "SLUG"},
		{Name: "endpoint", Short: "endpoint path with --app (default /mcp)", Value: "PATH"},
		{Name: "token-env", Short: "environment variable containing an MCP client token", Value: "ENV"},
		{Name: "legacy", Short: "check legacy compatibility (doctor), or use protocol 2025-11-25"},
		{Name: "tool", Short: "tool to execute (call)", Value: "NAME"},
		{Name: "uri", Short: "resource URI to read (resource-read)", Value: "URI"},
		{Name: "prompt", Short: "prompt to render (prompt-get)", Value: "NAME"},
		{Name: "stream-tool", Short: "explicitly execute a tool to verify live progress (doctor)", Value: "NAME"},
		{Name: "arguments", Short: "tool or prompt arguments as a JSON object", Value: "JSON"},
		{Name: "arguments-file", Short: "JSON file containing tool or prompt arguments", Value: "PATH"},
		{Name: "name", Short: "connection name (config)", Value: "NAME"},
		{Name: "timeout", Short: "total diagnostic timeout (default 30s)", Value: "DURATION"},
	}
	callFlags := append(append([]cliFlag{}, remote...),
		cliFlag{Name: "interactive", Short: "answer modern MCP input forms in the terminal"},
		cliFlag{Name: "input-responses-file", Short: "JSON file with elicitation responses keyed by request ID", Value: "PATH"},
		cliFlag{Name: "tasks", Short: "accept modern MCP task handles for later inspection"},
		cliFlag{Name: "task-submission-key", Short: "saved UUIDv7 for retrying a Task submission (requires --tasks)", Value: "UUID"},
		cliFlag{Name: "task-receipt", Short: "save a private Task receipt before submission (requires --tasks)", Value: "FILE"},
		cliFlag{Name: "retry-submission", Short: "retry the original Task submission using an existing --task-receipt"},
		cliFlag{Name: "defer-form-input", Short: "allow a keyed Task to request forms for a later wait"},
		cliFlag{Name: "wait", Short: "wait for a task result; request cancellation on timeout"},
	)
	completionFlags := append([]cliFlag{}, remote[:4]...)
	completionFlags = append(completionFlags,
		cliFlag{Name: "legacy", Short: "use protocol 2025-11-25"},
		cliFlag{Name: "prompt", Short: "prompt name to complete", Value: "NAME"},
		cliFlag{Name: "resource-template", Short: "resource URI template to complete", Value: "URI-TEMPLATE"},
		cliFlag{Name: "argument", Short: "prompt argument or template variable name", Value: "NAME", Req: true},
		cliFlag{Name: "value", Short: "partial value; empty requests the first suggestions", Value: "TEXT", Req: true},
		cliFlag{Name: "context", Short: "previously resolved arguments as a JSON object", Value: "JSON"},
		cliFlag{Name: "context-file", Short: "read previous arguments from a JSON file", Value: "PATH"},
		cliFlag{Name: "timeout", Short: "total completion request timeout (default 30s)", Value: "DURATION"},
	)
	taskInboxFlags := append(append([]cliFlag{}, remote[:4]...),
		cliFlag{Name: "status", Short: "filter by retained Task status", Value: "STATUS", ClosedSet: []string{"working", "input_required", "completed", "failed", "cancelled"}},
		cliFlag{Name: "limit", Short: "maximum entries on this page (1–50, default 20)", Value: "N"},
		cliFlag{Name: "cursor", Short: "nextCursor from the previous page (single-page reads)", Value: "CURSOR"},
		cliFlag{Name: "watch", Short: "follow new and changed inbox entries as JSON lines"},
		cliFlag{Name: "once", Short: "exit after printing one inbox event (requires --watch)"},
		cliFlag{Name: "wait-timeout", Short: "total time to wait for the first event (requires --watch --once)", Value: "DURATION"},
		cliFlag{Name: "checkpoint-file", Short: "save inbox watch progress to a private file (requires --watch)", Value: "FILE"},
		cliFlag{Name: "interval", Short: "time between watch scans (1s–1h, default 30s)", Value: "DURATION"},
		cliFlag{Name: "timeout", Short: "deadline for one inbox read or watch scan (default 30s)", Value: "DURATION"},
	)
	taskRemote := append(append([]cliFlag{}, remote...), cliFlag{Name: "task-id", Short: "opaque task ID (task-get, task-wait, task-respond or task-cancel)", Value: "ID"})
	taskStatusFlags := append(append([]cliFlag{}, taskRemote...),
		cliFlag{Name: "metadata-only", Short: "show Task metadata and next action"},
		cliFlag{Name: "read-result", Short: "read a completed Task result from a private receipt"},
		cliFlag{Name: "task-submission-key", Short: "find a retained Task by saved UUIDv7", Value: "UUID"},
		cliFlag{Name: "task-receipt", Short: "find a retained Task from a private receipt (repeatable with --metadata-only)", Value: "FILE"},
		cliFlag{Name: "receipt-dir", Short: "list private Task receipts in one directory (with --metadata-only)", Value: "DIR"},
		cliFlag{Name: "write-input-template", Short: "write pending forms to a new private file", Value: "FILE"},
	)
	for i := range callFlags {
		if callFlags[i].Name == "timeout" {
			callFlags[i].Short = "total request timeout (default 30s; interactive/--wait 5m)"
		}
	}
	taskCancelFlags := append(append([]cliFlag{}, taskRemote...),
		cliFlag{Name: "task-receipt", Short: "cancel a retained Task from a private receipt instead of supplying the Task ID", Value: "FILE"},
	)
	taskRespondFlags := append(append([]cliFlag{}, remote[:4]...),
		cliFlag{Name: "task-receipt", Short: "private receipt for the retained Task", Value: "FILE"},
		cliFlag{Name: "task-id", Short: "Task ID from the inbox or a Task submission", Value: "ID"},
		cliFlag{Name: "reviewed-input-file", Short: "answer forms from a reviewed private Task input template", Value: "FILE", Req: true},
		cliFlag{Name: "timeout", Short: "total request timeout (default 30s)", Value: "DURATION"},
	)
	taskWaitFlags := append(append([]cliFlag{}, taskRemote...),
		cliFlag{Name: "task-receipt", Short: "resume a retained Task from a private receipt instead of supplying the Task ID", Value: "FILE"},
		cliFlag{Name: "interactive", Short: "answer modern MCP task input forms in the terminal"},
		cliFlag{Name: "input-responses-file", Short: "JSON file with elicitation responses keyed by request ID", Value: "PATH"},
		cliFlag{Name: "reviewed-input-file", Short: "answer forms from a reviewed private Task input template", Value: "FILE"},
		cliFlag{Name: "cancel-on-timeout", Short: "request cancellation when the resumed wait times out"},
	)
	for i := range taskWaitFlags {
		if taskWaitFlags[i].Name == "timeout" {
			taskWaitFlags[i].Short = "total task wait timeout (default 5m)"
		}
	}
	return cliCommand{Name: "mcp", DocSlug: "mcp", Short: "Connect agents to Gregale, or scaffold and deploy MCP servers", Subcommands: []cliSub{
		{Name: "tool-connection", Short: "Manage owner-approved execution OAuth connections", Subcommands: []cliSub{
			{Name: "create", Short: "Create an immutable execution connection from reviewed provider config", Flags: []cliFlag{{Name: "id", Short: "caller-retained connection UUID", Value: "UUID", Req: true}, {Name: "config", Short: "owner-reviewed execution OAuth JSON configuration", Value: "PATH", Req: true}}},
			{Name: "connect", Short: "Authorize a new guided execution connection through browser PKCE", Flags: []cliFlag{{Name: "id", Short: "exact new guided connection UUID", Value: "UUID", Req: true}, {Name: "callback-port", Short: "IPv4 loopback callback port; 0 chooses a dynamic port", Value: "PORT"}, {Name: "timeout", Short: "browser authorization deadline, at most 5m", Value: "DURATION"}}},
			{Name: "reconnect", Short: "Replace a guided connection with a new identity and new authorization", Flags: []cliFlag{{Name: "id", Short: "exact new guided connection UUID", Value: "UUID", Req: true}, {Name: "from", Short: "old guided connection to replace and locally revoke", Value: "UUID", Req: true}, {Name: "callback-port", Short: "IPv4 loopback callback port; 0 chooses a dynamic port", Value: "PORT"}, {Name: "timeout", Short: "browser authorization deadline, at most 5m", Value: "DURATION"}}},
			{Name: "get", Short: "Read execution connection state without credentials", Flags: []cliFlag{{Name: "id", Short: "exact connection UUID", Value: "UUID", Req: true}}},
			{Name: "list", Short: "List retained execution connections", Flags: []cliFlag{{Name: "cursor", Short: "opaque continuation", Value: "CURSOR"}, {Name: "limit", Short: "page size 1-20", Value: "N"}}},
			{Name: "revoke", Short: "Revoke execution authority without deleting its identity", Flags: []cliFlag{{Name: "id", Short: "exact connection UUID", Value: "UUID", Req: true}}},
		}},
		{Name: "invocation-run", Short: "Run one journaled registered-tool invocation; arguments come on stdin", Flags: []cliFlag{{Name: "id", Short: "queued invocation UUID", Value: "ID", Req: true}, {Name: "token-env", Short: "named MCP_* application OAuth token", Value: "ENV"}, {Name: "delegated", Short: "use the current connection exact native invocation grant", Bool: true}}},
		{Name: "tool-publication", Short: "Review private candidate test authority and publication receipts", Subcommands: []cliSub{
			{Name: "get", Short: "Inspect publication and candidate test approval metadata", Flags: []cliFlag{{Name: "id", Short: "exact publication identity", Value: "SHA256", Req: true}}},
			{Name: "approve", Short: "Approve candidate tests with a sealed token or an OAuth connection", Flags: []cliFlag{{Name: "id", Short: "exact publication identity", Value: "SHA256", Req: true}, {Name: "request-sha256", Short: "reviewed candidate test request digest", Value: "SHA256", Req: true}, {Name: "credential-secret-ref", Short: "owner-selected secret:MCP_* test token reference; exclusive with connection", Value: "REF"}, {Name: "credential-connection-id", Short: "owner-approved execution OAuth connection UUID; exclusive with secret reference", Value: "UUID"}, {Name: "approve-readiness-roles", Short: "approve candidate use of the reviewed policy's separate role credentials", Bool: true}}},
			{Name: "revoke", Short: "Revoke pending or running candidate test authority", Flags: []cliFlag{{Name: "id", Short: "exact publication identity", Value: "SHA256", Req: true}, {Name: "request-sha256", Short: "reviewed candidate test request digest", Value: "SHA256", Req: true}}},
		}},
		{Name: "tool-grant", Short: "Delegate one exact published tool to an existing agent connection", Subcommands: []cliSub{
			{Name: "create", Short: "Create an immutable expiring tool grant as the personal owner", Flags: []cliFlag{{Name: "id", Short: "caller-retained grant UUID", Value: "UUID", Req: true}, {Name: "connection-key", Short: "existing native agent connection key UUID", Value: "UUID", Req: true}, {Name: "version", Short: "exact publication version", Value: "SHA256", Req: true}, {Name: "tool", Short: "exact published tool name", Value: "NAME", Req: true}, {Name: "expires-at", Short: "absolute RFC3339 expiry within 30 days", Value: "TIME", Req: true}, {Name: "allow-invocation", Short: "allow exact invocation within separate connection consent", Bool: true}, {Name: "credential-secret-ref", Short: "existing secret:MCP_* token reference for a private invocation grant", Value: "REF"}, {Name: "credential-connection-id", Short: "owner-approved execution OAuth connection UUID; exclusive with secret reference", Value: "UUID"}}},
			{Name: "get", Short: "Read a retained tool grant", Flags: []cliFlag{{Name: "id", Short: "exact grant UUID", Value: "UUID", Req: true}}},
			{Name: "list", Short: "List the personal account's retained tool grants", Flags: []cliFlag{{Name: "cursor", Short: "opaque continuation", Value: "CURSOR"}, {Name: "limit", Short: "page size 1-20", Value: "N"}}},
			{Name: "revoke", Short: "Revoke a grant without deleting its identity", Flags: []cliFlag{{Name: "id", Short: "exact grant UUID", Value: "UUID", Req: true}}},
		}},
		{Name: "serve", Short: "Expose Gregale management tools over stdio or OAuth HTTP", Flags: []cliFlag{
			{Name: "transport", Short: "management MCP transport (default stdio)", Value: "TRANSPORT", ClosedSet: []string{"stdio", "streamable-http"}},
			{Name: "timeout", Short: "per-tool API timeout (default 30s, maximum 1m)", Value: "DURATION"},
			{Name: "allow-writes", Short: "enable reviewed release actions and local job dispatch/cancellation", Bool: true},
			{Name: "allow-tool-invocation", Short: "enable exact-grant open-tool invocation on HTTP connections", Bool: true},
			{Name: "tools", Short: "toolsets to list, comma-separated: core, release, diagnose, provision, operate, execute, build-tools, registry, invoke, sandbox, sandbox-tools, missions, web-agents or all (default core)", Value: "TOOLSETS"},
			{Name: "listen", Short: "HTTP listen address behind TLS proxy (default 127.0.0.1:8787)", Value: "ADDR"},
			{Name: "resource-url", Short: "public HTTPS URL ending in /mcp (required for HTTP)", Value: "URL"},
			{Name: "oauth-onboarding", Short: "remote onboarding (default browser)", Value: "MODE", ClosedSet: []string{"browser", "api-key"}},
			{Name: "state-file", Short: "private encrypted remote state file", Value: "PATH"},
			{Name: "admin-socket", Short: "optional owner-protected Unix socket for listing and revoking HTTP grants", Value: "PATH"},
			{Name: "metrics-listen", Short: "optional literal loopback IP:port for private management MCP Prometheus metrics", Value: "ADDR"},
			{Name: "state-key-file", Short: "independent private 32-byte state encryption key file", Value: "PATH"},
			{Name: "oauth-redirect-uri", Short: "allowed OAuth callback; repeat; omit loopback HTTP port for ephemeral ports", Value: "URI"},
		}, Examples: []string{"gregale mcp serve --transport stdio", "gregale --profile staging mcp serve --timeout 15s"}},
		{Name: "connect", Short: "Add Gregale's hosted MCP server to your agents", Notes: []string{"With no --client, connects the clients it finds on this machine, asking for each one in a terminal.", "The agent signs in through your browser the first time it connects; nothing secret is written. --headless mints an agent key instead and the config reads it from GREGALE_AGENT_KEY. The key holds deploy:write, or only sandboxes:write when --toolsets is sandbox alone; --ci does the same unless --scopes names the scopes.", "Claude Code is configured with claude mcp add; Codex's ~/.codex/config.toml gets only its [mcp_servers.gregale] table; Cursor, VS Code, Windsurf and Antigravity get a gregale entry in their JSON config, keeping everything else; Antigravity signs in only through the browser, so --headless skips it. Claude Desktop adds remote servers only in its settings, so connect prints those steps.", "--check changes nothing: it checks the hosted endpoint, each client's gregale entry, this directory's .mcp.json, the agent key in GREGALE_AGENT_KEY, your connected agents and approval requests waiting for you, and names the fix for each problem. It exits 1 when a check fails.", "--ci stores no key: it creates an agent connection that only .github/workflows/gregale-agent.yml on the branch (--branch, default the repository's default) may act as. Each run trades GitHub's OIDC token for a one-hour token; pull request runs are refused. --key stores an agent key as the GREGALE_AGENT_KEY secret instead. --force on a repository with that secret switches it to keyless, deleting the secret and revoking its key."}, Examples: []string{"gregale mcp connect", "gregale mcp connect --client codex --toolsets core,operate", "gregale mcp connect --client claude-code --project", "gregale mcp connect --headless --yes", "gregale mcp connect --check", "gregale mcp connect --ci --repo acme/api", "gregale mcp connect --ci --repo acme/api --branch release", "gregale mcp connect --headless --toolsets sandbox --yes"}, Flags: []cliFlag{
			{Name: "client", Short: "claude-code, codex, cursor, vscode, windsurf, antigravity or claude-desktop; repeatable (default: every client found)", Value: "NAME"},
			{Name: "project", Short: "write this project's .mcp.json instead of the user-wide config", Bool: true},
			{Name: "toolsets", Short: "MCP toolsets to list, comma-separated (default core)", Value: "LIST"},
			{Name: "headless", Short: "mint an agent key for an agent with no person at a browser", Bool: true},
			{Name: "force", Short: "replace an existing gregale entry that differs", Bool: true},
			{Name: "dry-run", Short: "show what would be written", Bool: true},
			{Name: "yes", Short: "connect every client found without asking", Bool: true},
			{Name: "check", Short: "only check why an agent does not see Gregale; changes nothing", Bool: true},
			{Name: "ci", Short: "set up an agent in GitHub Actions: a keyless agent connection and its workflow", Bool: true},
			{Name: "repo", Short: "GitHub repository for --ci (default: the current clone's)", Value: "OWNER/NAME"},
			{Name: "branch", Short: "branch the keyless --ci workflow runs on (default: the repository's default branch)", Value: "NAME"},
			{Name: "key", Short: "with --ci, store an agent key as the repository secret GREGALE_AGENT_KEY instead", Bool: true},
			{Name: "scopes", Short: "agent key scopes for --ci (default: what --toolsets needs; agent,deploy:write for core)", Value: "LIST"},
			{Name: "approvals", Short: "kinds of action the --ci key needs approval for (default: the account's, billing only unless changed; all; none)", Value: "LIST"},
		}},
		{Name: "approval-defaults", Short: "Show or choose what your agents ask a person to approve", Positionals: []string{"[<list>]"}, Notes: []string{"By default an agent asks a person only before billing changes; everything else it does without waiting. Choose more here for every agent of the account that did not choose its own, existing ones included.", "Categories: delete, production, credentials, billing, undo; all or none. An undo also asks when production or delete is chosen.", "An organization's approval floor and an agent's monthly budget still apply whatever you choose.", "Changing it needs an admin credential; an agent key cannot."}, Examples: []string{"gregale mcp approval get", "gregale mcp approval set delete,production,billing", "gregale mcp approval set all", "gregale mcp approval set --reset"}, Flags: []cliFlag{
			{Name: "set", Short: "kinds of action to approve: delete, production, credentials, billing, undo, all or none", Value: "LIST"},
			{Name: "reset", Short: "return to the platform default (billing only)", Bool: true},
		}},
		{Name: "approval-channels", Short: "Show or choose the channels that get agent approval requests", Notes: []string{"These notification channels also get your agents' approval requests. Without flags, shows them. Each request still emails the person who connected the agent.", "Changing them needs an admin credential; an agent key cannot."}, Examples: []string{"gregale mcp server approval channels", "gregale mcp server approval channels --set ops-slack", "gregale mcp server approval channels --clear"}, Flags: []cliFlag{
			{Name: "set", Short: "replace with these comma-separated notification channel names", Value: "NAME,NAME"},
			{Name: "clear", Short: "remove every channel; requests go to email only", Bool: true},
		}},
		{Name: "connections", Short: "List or revoke the agents connected to your account", Subcommands: []cliSub{
			{Name: "status", Short: "Inspect agent changes, approvals, budget and undo status", Positionals: []string{"[<id>]"}, Notes: []string{"Shows the last change, pending approvals, budget used and undoable changes for each agent.", "Without an id, one row per connected agent; with an id, that agent in detail, with its pending approval requests and their review links.", "Undoable counts the agent's changes of the last 7 days that `gregale mcp connection undo` can reverse. A ? means that part could not be read."}, Examples: []string{"gregale mcp connection status", "gregale mcp connection status 0f6c2a1e-1d4b-4a8e-9a55-3c2b7d9e1f00"}},
			{Name: "approvals", Short: "Show or choose what one agent asks a person to approve", Positionals: []string{"<id>", "[<list>]"}, Notes: []string{"Overrides your account's default (gregale mcp approval get) for one agent; --reset makes it follow the default again.", "Categories: delete, production, credentials, billing, undo; all or none. An organization's floor and the agent's budget still apply.", "Changing it needs an admin credential; an agent can read its own but not change it."}, Examples: []string{"gregale mcp connection approval get 3f2c9a7e-1b4d-4c8e-9f0a-6d5e4c3b2a19", "gregale mcp connection approval set 3f2c9a7e-1b4d-4c8e-9f0a-6d5e4c3b2a19 delete,production", "gregale mcp connection approval set 3f2c9a7e-1b4d-4c8e-9f0a-6d5e4c3b2a19 none", "gregale mcp connection approval set 3f2c9a7e-1b4d-4c8e-9f0a-6d5e4c3b2a19 --reset"}, Flags: []cliFlag{{Name: "set", Short: "kinds of action to approve: delete, production, credentials, billing, undo, all or none", Value: "LIST"}, {Name: "reset", Short: "follow the account's default again", Bool: true}}},
			{Name: "budget", Short: "Show or set an agent's monthly budget for always-on capacity", Positionals: []string{"[<id>]"}, Notes: []string{"The budget counts the always-on capacity an agent adds: warm instances, scaling-schedule floors and prewarms, priced at the overage rate. Past it, a person approves each change.", "Without a budget of its own an agent gets half the plan's default spend cap. An organization's --max-budget caps every agent acting in it.", "Setting a budget needs an admin credential; an agent reads its own with --self."}, Examples: []string{"gregale mcp connection budget 3f2c9a7e-1b4d-4c8e-9f0a-6d5e4c3b2a19", "gregale mcp connection budget 3f2c9a7e-1b4d-4c8e-9f0a-6d5e4c3b2a19 --set 40", "gregale mcp connection budget --self --json"}, Flags: []cliFlag{{Name: "self", Short: "the calling agent's own budget", Bool: true}, {Name: "set", Short: "monthly budget in US dollars", Value: "USD"}, {Name: "unlimited", Short: "no budget of its own; an organization's ceiling still applies", Bool: true}, {Name: "default", Short: "return to the plan's default budget", Bool: true}}},
			{Name: "limits", Short: "Show or set an agent's sandbox, write-rate and failure limits", Positionals: []string{"[<id>]"}, Notes: []string{"Every agent gets the plan's defaults: open sandboxes it holds, open sandboxes one keyless CI run holds, and writes a minute. Past a limit its request answers 429.", "25 failed writes in a row pause the agent's writes for 10 minutes; its reads still work. The person who connected it gets an email, and account webhooks subscribed to agent.connection.paused an event, at most once an hour.", "A value takes a whole number up to the plan's max, or default. Changing limits or resuming needs an admin credential; an agent reads its own with --self."}, Examples: []string{"gregale mcp connection limit get 3f2c9a7e-1b4d-4c8e-9f0a-6d5e4c3b2a19", "gregale mcp connection limit set 3f2c9a7e-1b4d-4c8e-9f0a-6d5e4c3b2a19 --sandboxes 3 --writes-per-minute 30", "gregale mcp connection limit set 3f2c9a7e-1b4d-4c8e-9f0a-6d5e4c3b2a19 --resume", "gregale mcp connection limit get --self --json"}, Flags: []cliFlag{{Name: "self", Short: "the calling agent's own limits", Bool: true}, {Name: "sandboxes", Short: "open sandboxes the agent may hold, or default", Value: "N"}, {Name: "run-sandboxes", Short: "open sandboxes one keyless CI run may hold, or default", Value: "N"}, {Name: "writes-per-minute", Short: "writes a minute, or default", Value: "N"}, {Name: "default", Short: "return every limit to the plan's default", Bool: true}, {Name: "resume", Short: "end a failure-breaker pause now", Bool: true}}},
			{Name: "plan-mandate", Short: "Show or set the plan an agent may upgrade to without asking", Positionals: []string{"[<id>]"}, Notes: []string{"With a mandate, the agent moves your account to a higher plan, up to the one you name, and your subscription is charged. Without one, a person approves each upgrade. A first paid plan still needs a checkout.", "A mandate covers upgrades only. The account gets an email each time it is used, and lowering or cancelling the plan ends every mandate.", "Setting one needs an admin credential; an agent reads its own with --self. Agents that act in an organization cannot have one."}, Examples: []string{"gregale mcp connection mandate get 3f2c9a7e-1b4d-4c8e-9f0a-6d5e4c3b2a19", "gregale mcp connection mandate set 3f2c9a7e-1b4d-4c8e-9f0a-6d5e4c3b2a19 --max-plan pro --days 30", "gregale mcp connection mandate set 3f2c9a7e-1b4d-4c8e-9f0a-6d5e4c3b2a19 --clear", "gregale mcp connection mandate get --self --json"}, Flags: []cliFlag{{Name: "self", Short: "the calling agent's own mandate", Bool: true}, {Name: "max-plan", Short: "highest plan the agent may upgrade to without asking", Value: "hobby|pro|scale"}, {Name: "days", Short: "days until the mandate ends, 1 to 365 (default 90)", Value: "N"}, {Name: "clear", Short: "remove the mandate", Bool: true}}},
			{Name: "undo", Short: "Undo what an agent changed", Positionals: []string{"<id>"}, Notes: []string{"Prints the agent's changes newest first, with what undoing each will do, then undoes them once you confirm (or with --yes). It restores app settings, scaling and env vars, rolls back or cancels deploys, cancels prewarms, deletes what the agent created and brings back what it deleted; a secret change, and kinds Gregale cannot undo yet, are listed as not undoable.", "A change someone made again since is left unless you pass --force. Changes are kept 7 days, and each is undone once.", "Undoing needs an admin credential; an agent cannot undo."}, Examples: []string{"gregale mcp connection undo 3f2c9a7e-1b4d-4c8e-9f0a-6d5e4c3b2a19 --plan", "gregale mcp connection undo 3f2c9a7e-1b4d-4c8e-9f0a-6d5e4c3b2a19 --since 2h", "gregale mcp connection undo 3f2c9a7e-1b4d-4c8e-9f0a-6d5e4c3b2a19 --entry 9b1d2c3e-4f5a-6b7c-8d9e-0f1a2b3c4d5e --yes"}, Flags: []cliFlag{{Name: "since", Short: "undo changes from this long ago or since an RFC 3339 time (default 24h)", Value: "DURATION"}, {Name: "entry", Short: "undo only this activity entry (repeatable)", Value: "ID"}, {Name: "force", Short: "also undo changes someone changed again since", Bool: true}, {Name: "org", Short: "an organization's agent, for its owners and admins", Value: "SLUG"}, {Name: "plan", Short: "print the plan and stop", Bool: true}, {Name: "yes", Short: "undo without asking", Bool: true}}},
			{Name: "activity", Short: "List an agent's write requests of the last 7 days", Positionals: []string{"[<id>]"}, Notes: []string{"Each row is a POST, PUT, PATCH or DELETE the agent's key made: time, path, status and the approval it used.", "The person who connected the agent, and owners and admins of its organization (--org), can read it; an agent reads its own with --self.", "A request a keyless CI run made shows the run in the RUN column (run ID/attempt), with its repository, commit and link; --run lists one run's requests."}, Examples: []string{"gregale mcp connection activity 3f2c9a7e-1b4d-4c8e-9f0a-6d5e4c3b2a19", "gregale mcp connection activity 3f2c9a7e-1b4d-4c8e-9f0a-6d5e4c3b2a19 --run 12345678901", "gregale mcp connection activity --self --json"}, Flags: []cliFlag{{Name: "self", Short: "the calling agent's own activity", Bool: true}, {Name: "org", Short: "an organization's agent, for its owners and admins", Value: "SLUG"}, {Name: "run", Short: "only this keyless CI run's requests: the GitHub Actions run ID", Value: "RUN_ID"}, {Name: "before", Short: "next_before cursor from an earlier page", Value: "CURSOR"}, {Name: "limit", Short: "rows per page, 1 to 200 (default 50)", Value: "N"}}},
			{Name: "list", Short: "List connected agents: hosted MCP sign-ins and agent keys", Notes: []string{"With --socket, an operator lists a bridge's grants through its local admin socket instead."}, Examples: []string{"gregale mcp connection list"}, Flags: []cliFlag{{Name: "org", Short: "an organization's agents, for its owners and admins", Value: "SLUG"}, {Name: "socket", Short: "owner-protected management control socket (operators)", Value: "PATH"}, {Name: "limit", Short: "page size from 1 to 100 (with --socket, default 20)", Value: "N"}, {Name: "offset", Short: "non-negative page offset (with --socket)", Value: "N"}}},
			{Name: "revoke", Short: "Revoke one connected agent, or all of them", Positionals: []string{"[<id>]"}, Notes: []string{"Revoking a connection revokes the API key the agent uses; it must sign in again.", "With --socket and --grant-id, an operator revokes one bridge grant instead."}, Examples: []string{"gregale mcp connection revoke 3f2c9a7e-1b4d-4c8e-9f0a-6d5e4c3b2a19", "gregale mcp connection revoke --all"}, Flags: []cliFlag{{Name: "all", Short: "revoke every agent connected to the account", Bool: true}, {Name: "org", Short: "an organization's agents, for its owners and admins", Value: "SLUG"}, {Name: "socket", Short: "owner-protected management control socket (operators)", Value: "PATH"}, {Name: "grant-id", Short: "exact active bridge grant ID to revoke (with --socket)", Value: "ID"}}},
		}},

		{Name: "readiness", Short: "Check deployment public MCP readiness without executing tools", Subcommands: []cliSub{{Name: "pagerduty", Short: "Configure native PagerDuty readiness incidents", Subcommands: []cliSub{
			{Name: "acknowledgements", Short: "Sync signed PagerDuty acknowledgements into readiness reminders", Subcommands: []cliSub{
				{Name: "get", Short: "Read masked webhook configuration", Flags: append(mcpReminderDefaultsFlags(false), cliFlag{Name: "destination", Short: "native PagerDuty receiver", Value: "primary|fallback"})},
				{Name: "set", Short: "Bind a service and webhook subscription signing secret", Flags: append(mcpReminderDefaultsFlags(true), cliFlag{Name: "destination", Short: "native PagerDuty receiver; default primary", Value: "primary|fallback"}, cliFlag{Name: "expected-pagerduty-version", Short: "current native primary version; required for primary", Value: "N"}, cliFlag{Name: "expected-fallback-version", Short: "current fallback version; required for fallback", Value: "N"}, cliFlag{Name: "service-id", Short: "PagerDuty service ID", Value: "ID", Req: true}, cliFlag{Name: "secret-env", Short: "environment variable containing the webhook signing secret", Value: "ENV", Req: true}, cliFlag{Name: "sync-unacknowledgements", Short: "resume bounded reminders after matching provider unacknowledgements (opt-in)", Bool: true})},
				{Name: "disable", Short: "Revoke webhook signing credentials immediately", Flags: append(mcpReminderDefaultsFlags(true), cliFlag{Name: "destination", Short: "native PagerDuty receiver; omission selects the original callback binding", Value: "primary|fallback"})},
				{Name: "events", Short: "Page through durable provider acknowledgement receipts", Flags: append(mcpReminderDefaultsFlags(false), cliFlag{Name: "before", Short: "opaque event cursor", Value: "CURSOR"}, cliFlag{Name: "limit", Short: "page size 1–50", Value: "N"})},
			}},
			{Name: "get", Short: "Read masked PagerDuty settings", Flags: mcpReminderDefaultsFlags(false)},
			{Name: "set", Short: "Use PagerDuty as primary for unattempted incidents", Flags: append(mcpReminderDefaultsFlags(true), cliFlag{Name: "key-env", Short: "environment variable containing the integration key", Value: "ENV", Req: true}, cliFlag{Name: "region", Short: "PagerDuty Events API region (default us)", Value: "us|eu"})},
			{Name: "disable", Short: "Restore webhook primary for unattempted incidents", Flags: mcpReminderDefaultsFlags(true)},
		}}, {Name: "reminder-defaults", Short: "Configure reminder defaults for future incidents", Subcommands: []cliSub{
			{Name: "get", Short: "Read the rule reminder defaults", Flags: mcpReminderDefaultsFlags(false)},
			{Name: "set", Short: "Set reminders inherited by new incidents", Flags: append(mcpReminderDefaultsFlags(true), cliFlag{Name: "interval-seconds", Short: "reminder interval, 60–86400 seconds", Value: "N", Req: true}, cliFlag{Name: "max-reminders", Short: "per-incident reminder budget, 1–10", Value: "N", Req: true})},
			{Name: "disable", Short: "Disable reminders for future incidents", Flags: mcpReminderDefaultsFlags(true)},
		}},
			{Name: "fallback", Short: "Configure webhook or native PagerDuty readiness fallback", Subcommands: []cliSub{
				{Name: "get", Short: "Read the masked fallback policy", Flags: mcpFallbackFlags(false)},
				{Name: "set", Short: "Enable fallback for incidents not yet attempted", Flags: append(mcpFallbackFlags(true), cliFlag{Name: "provider", Short: "fallback provider; default webhook", Value: "webhook|pagerduty"}, cliFlag{Name: "webhook-url", Short: "public HTTP(S) receiver for webhook fallback", Value: "URL"}, cliFlag{Name: "secret-env", Short: "environment variable holding webhook signing secret", Value: "VAR"}, cliFlag{Name: "key-env", Short: "environment variable holding PagerDuty integration key", Value: "VAR"}, cliFlag{Name: "region", Short: "PagerDuty region; default us", Value: "us|eu"}, cliFlag{Name: "after-failures", Short: "completed primary failures, 1–10", Value: "N", Req: true})},
				{Name: "disable", Short: "Disable fallback for new incidents", Flags: mcpFallbackFlags(true)},
			}}, {Name: "attention", Short: "Acknowledge readiness incidents and configure bounded reminders", Subcommands: []cliSub{
				{Name: "list", Short: "List open incidents and attention state", Flags: []cliFlag{{Name: "app", Short: "owning app slug", Value: "SLUG", Req: true}, {Name: "scope", Short: "environment; includes all-environment incidents", Value: "SCOPE"}, {Name: "after", Short: "incident UUID cursor", Value: "UUID"}, {Name: "limit", Short: "page size 1–50", Value: "N"}, {Name: "include-resolved", Short: "include resolved incident attention", Bool: true}}},
				{Name: "history", Short: "List retained acknowledgement and policy decisions", Flags: []cliFlag{{Name: "app", Short: "owning app slug", Value: "SLUG", Req: true}, {Name: "incident", Short: "incident", Value: "UUID", Req: true}, {Name: "before", Short: "attention history cursor", Value: "CURSOR"}, {Name: "limit", Short: "page size 1–50", Value: "N"}}},
				{Name: "acknowledge", Short: "Record ownership without changing readiness", Flags: append(mcpAttentionActionFlags(), cliFlag{Name: "expires-at", Short: "optional absolute RFC3339 expiry", Value: "TIME"})},
				{Name: "release", Short: "Release acknowledgement and preserve its history", Flags: mcpAttentionActionFlags()},
				{Name: "configure", Short: "Set a finite reminder interval and lifetime budget", Flags: append(mcpAttentionActionFlags(), cliFlag{Name: "interval", Short: "whole-second interval 1m–24h; zero disables", Value: "DURATION", Req: true}, cliFlag{Name: "max-reminders", Short: "lifetime limit 1–10; zero disables", Value: "N", Req: true})},
			}}, {Name: "notifications", Short: "Inspect readiness notification queues and recover blocked delivery", Subcommands: []cliSub{
				{Name: "list", Short: "Show queue heads, age and delivery blockers", Flags: []cliFlag{{Name: "app", Short: "owning app slug", Value: "SLUG", Req: true}, {Name: "scope", Short: "environment; includes all-environment rules", Value: "SCOPE"}, {Name: "after", Short: "rule UUID cursor", Value: "UUID"}, {Name: "limit", Short: "page size 1–50", Value: "N"}}},
				{Name: "retry", Short: "Make a failed head eligible for the next evaluator pass", Flags: mcpNotificationActionFlags()},
				{Name: "abandon", Short: "Permanently stop a head notification and allow the queue to advance", Flags: mcpNotificationActionFlags()},
			}}, {Name: "maintenance", Short: "Silence MCP readiness notifications (alert rules still deliver)", Subcommands: []cliSub{
				{Name: "list", Short: "List maintenance windows including expired and cancelled history", Flags: []cliFlag{{Name: "app", Short: "owning app slug", Value: "SLUG", Req: true}, {Name: "scope", Short: "environment (default default)", Value: "SCOPE"}, {Name: "before", Short: "history cursor", Value: "CURSOR"}, {Name: "limit", Short: "page size 1–50", Value: "N"}}},
				{Name: "create", Short: "Silence MCP readiness notifications while still recording incidents", Flags: []cliFlag{{Name: "app", Short: "owning app slug", Value: "SLUG", Req: true}, {Name: "scope", Short: "exact environment (default default)", Value: "SCOPE"}, {Name: "start", Short: "RFC3339 start (default now)", Value: "TIME"}, {Name: "end", Short: "RFC3339 end; mutually exclusive with duration", Value: "TIME"}, {Name: "duration", Short: "duration from start up to 720h", Value: "DURATION"}, {Name: "reason", Short: "maintenance reason", Value: "TEXT", Req: true}}},
				{Name: "cancel", Short: "End a window and retain cancellation attribution", Flags: []cliFlag{{Name: "app", Short: "owning app slug", Value: "SLUG", Req: true}, {Name: "id", Short: "maintenance window", Value: "UUID", Req: true}, {Name: "reason", Short: "cancellation reason", Value: "TEXT", Req: true}}},
			}}, {Name: "incidents", Short: "List readiness events with incident and notification status", Flags: []cliFlag{{Name: "app", Short: "owning app slug", Value: "SLUG", Req: true}, {Name: "scope", Short: "environment (default default; empty selects all)", Value: "SCOPE"}, {Name: "before", Short: "timeline cursor", Value: "CURSOR"}, {Name: "limit", Short: "page size 1–50", Value: "N"}}}, {Name: "policy", Short: "Manage environment readiness policies", Subcommands: []cliSub{
				{Name: "history", Short: "List environment policy revisions", Flags: []cliFlag{{Name: "app", Short: "owning app slug", Value: "SLUG", Req: true}, {Name: "scope", Short: "environment (default default)", Value: "SCOPE"}, {Name: "before-revision", Short: "history page cursor", Value: "UUID"}, {Name: "limit", Short: "page size 1–50 (default 20)", Value: "N"}}},
				{Name: "diff", Short: "Compare historical policy configuration", Flags: []cliFlag{{Name: "app", Short: "owning app slug", Value: "SLUG", Req: true}, {Name: "scope", Short: "environment (default default)", Value: "SCOPE"}, {Name: "from-revision", Short: "historical revision", Value: "UUID", Req: true}, {Name: "to-revision", Short: "comparison revision (default current)", Value: "UUID"}}},
				{Name: "restore", Short: "Restore as a new revision requiring fresh evidence", Flags: []cliFlag{{Name: "app", Short: "owning app slug", Value: "SLUG", Req: true}, {Name: "scope", Short: "environment (default default)", Value: "SCOPE"}, {Name: "revision", Short: "historical revision", Value: "UUID", Req: true}, {Name: "expected-revision", Short: "current policy revision CAS", Value: "UUID", Req: true}, {Name: "reason", Short: "audit reason", Value: "TEXT", Req: true}}},
				{Name: "get", Short: "Read an environment policy", Flags: []cliFlag{{Name: "app", Short: "owning app slug", Value: "SLUG", Req: true}, {Name: "scope", Short: "environment (default default)", Value: "SCOPE"}}},
				{Name: "set", Short: "Save a reviewed environment policy with revision CAS", Flags: []cliFlag{{Name: "app", Short: "owning app slug", Value: "SLUG", Req: true}, {Name: "scope", Short: "environment (default default)", Value: "SCOPE"}, {Name: "file", Short: "reviewed policy JSON", Value: "PATH", Req: true}}},
			}}}, Flags: []cliFlag{
			{Name: "app", Short: "owning app slug", Value: "SLUG", Req: true},
			{Name: "deployment", Short: "deployment UUID", Value: "UUID", Req: true},
			{Name: "endpoint", Short: "MCP path (default /mcp)", Value: "PATH"},
			{Name: "token-env", Short: "dedicated scoped probe token variable", Value: "ENV"},
			{Name: "baseline", Short: "expected role-visible MCP catalog lock", Value: "PATH"},
			{Name: "record", Short: "run and retain a server-side policy-bound probe", Bool: true},
			{Name: "role", Short: "configured probe role with --record (default default)", Value: "NAME"},
			{Name: "legacy", Short: "use the legacy protocol"},
			{Name: "timeout", Short: "overall deadline up to 30s", Value: "DURATION"},
		}, Examples: []string{"gregale mcp readiness --app my-mcp --release <uuid> --token-env MCP_PROBE_TOKEN --baseline gregale-mcp.lock.json --json"}},
		{Name: "init", Short: "Create an MCP starter in Node, Go or Python", Flags: []cliFlag{
			{Name: "path", Short: "empty destination directory", Value: "DIR", Req: true},
			{Name: "language", Short: "starter language alias", Value: "LANGUAGE", ClosedSet: []string{"node", "go", "python"}},
			{Name: "runtime", Short: "starter language (node, go or python; default node)", Value: "RUNTIME", ClosedSet: []string{"node", "go", "python"}},
			{Name: "auth", Short: "access mode (default open)", Value: "MODE", ClosedSet: []string{"open", "external-oauth"}},
			{Name: "issuer", Short: "HTTPS OAuth issuer for private access", Value: "URL"},
			{Name: "jwks-url", Short: "HTTPS OAuth signing-key URL", Value: "URL"},
			{Name: "resource", Short: "canonical HTTPS MCP endpoint and token audience", Value: "URL"},
			{Name: "scopes", Short: "comma-separated required OAuth scopes", Value: "SCOPES"},
			{Name: "auth-app", Short: "Gregale Auth app whose OAuth server issues the tokens; sets --auth, --issuer and --jwks-url", Value: "NAME", Unreleased: true},
			{Name: "tasks", Short: "scaffold separate web, worker and observer task projects", Bool: true},
			{Name: "name", Short: "app slug prefix and task namespace (required with --tasks)", Value: "SLUG"},
		}, Examples: []string{"gregale mcp server init --path ./my-mcp", "gregale mcp server init --path ./my-mcp --runtime go", "gregale mcp server init --path ./my-mcp --runtime python", "gregale mcp server init --path ./private-mcp --auth external-oauth --issuer https://identity.example.com --jwks-url https://identity.example.com/jwks --resource https://mcp.example.com/mcp --scopes mcp:tools", "gregale mcp server init --path ./reports --tasks --name reports"}},
		{Name: "import", Short: "Generate Node MCP tools from selected public API operations", Flags: []cliFlag{
			{Name: "spec", Short: "OpenAPI JSON/YAML file, or - for stdin", Value: "FILE", Req: true},
			{Name: "path", Short: "empty destination directory", Value: "DIR", Req: true},
			{Name: "server-url", Short: "explicit public HTTPS API base URL", Value: "URL", Req: true},
			{Name: "operations", Short: "comma-separated exact operation IDs", Value: "IDS", Req: true},
		}, Examples: []string{"gregale mcp server import --spec api.yaml --operations listReports,getReport --server-url https://api.example.com/v1 --path ./report-tools"}},
		{Name: "capabilities", Short: "Show the built-in starter contract and runtime differences", Flags: []cliFlag{
			{Name: "runtime", Short: "filter to one starter runtime", Value: "RUNTIME", ClosedSet: []string{"node", "go", "python"}},
			{Name: "markdown", Short: "render the generated starter capability reference", Bool: true},
		}, Examples: []string{"gregale mcp server capabilities --json", "gregale mcp server capabilities --runtime python"}},

		{Name: "monitor", Short: "Manage reviewed catalog roles and OAuth connections", Subcommands: []cliSub{{Name: "setup", Short: "setup catalog observer", Flags: []cliFlag{{Name: "scope", Short: "connection environment (default when omitted)", Value: "VALUE"}, {Name: "app", Short: "HTTP MCP app slug", Value: "VALUE"}, {Name: "role", Short: "reviewed MCP authorization role", Value: "VALUE"}, {Name: "all-roles", Short: "aggregate all configured roles (status only)", Bool: true}, {Name: "oauth-revocation-endpoint", Short: "explicit HTTPS RFC 7009 endpoint", Value: "VALUE"}, {Name: "oauth-revocation-auth-method", Short: "revocation authentication: none, client_secret_basic or client_secret_post", Value: "VALUE"}, {Name: "oauth-profile", Short: "provider profile: generic (default), google or oidc", Value: "VALUE"}, {Name: "oauth-token-auth-method", Short: "none, client_secret_basic or client_secret_post", Value: "VALUE"}, {Name: "oauth-browser-redirect-uri", Short: "registered HTTPS console MCP callback URL", Value: "VALUE"}, {Name: "oauth-callback-port", Short: "fixed loopback port; 0 chooses a dynamic port", Value: "VALUE"}, {Name: "oauth-resource", Short: "reviewed HTTPS MCP resource indicator", Value: "VALUE"}, {Name: "oauth-issuer", Short: "reviewed HTTPS provider issuer", Value: "VALUE"}, {Name: "oauth-discovery-url", Short: "explicit HTTPS provider metadata URL", Value: "VALUE"}, {Name: "oauth-guided", Short: "use browser authorization instead of a refresh secret", Bool: true}, {Name: "oauth-authorization-endpoint", Short: "explicit HTTPS browser authorization endpoint", Value: "VALUE"}, {Name: "oauth-scopes", Short: "space-separated OAuth scopes", Value: "VALUE"}, {Name: "oauth-token-endpoint", Short: "explicit HTTPS OAuth token endpoint (managed setup)", Value: "VALUE"}, {Name: "oauth-client-id", Short: "OAuth client ID (managed setup)", Value: "VALUE"}, {Name: "oauth-refresh-secret-ref", Short: "app secret holding initial OAuth refresh token", Value: "VALUE"}, {Name: "oauth-client-secret-ref", Short: "optional app secret for confidential client authentication", Value: "VALUE"}, {Name: "managed", Short: "run a platform-managed observer (setup only)", Bool: true}, {Name: "secret-ref", Short: "app environment secret:NAME for the managed MCP token (setup only)", Value: "VALUE"}, {Name: "baseline", Short: "reviewed format-2 catalog baseline (setup only)", Value: "VALUE"}, {Name: "freshness-seconds", Short: "maximum observation age (setup only)", Value: "VALUE"}, {Name: "token-env", Short: "MCP client token environment variable name (setup/run)", Value: "VALUE"}, {Name: "endpoint", Short: "MCP endpoint path (managed setup/run)", Value: "VALUE"}, {Name: "interval", Short: "catalog check interval (managed setup/run)", Value: "VALUE"}, {Name: "timeout", Short: "per-check read and report deadline", Value: "VALUE"}}}, {Name: "disable", Short: "disable catalog observer", Flags: []cliFlag{{Name: "app", Short: "HTTP MCP app slug", Value: "VALUE"}, {Name: "role", Short: "reviewed MCP authorization role", Value: "VALUE"}, {Name: "all-roles", Short: "aggregate all configured roles (status only)", Bool: true}, {Name: "oauth-revocation-endpoint", Short: "explicit HTTPS RFC 7009 endpoint", Value: "VALUE"}, {Name: "oauth-revocation-auth-method", Short: "revocation authentication: none, client_secret_basic or client_secret_post", Value: "VALUE"}, {Name: "oauth-profile", Short: "provider profile: generic (default), google or oidc", Value: "VALUE"}, {Name: "oauth-token-auth-method", Short: "none, client_secret_basic or client_secret_post", Value: "VALUE"}, {Name: "oauth-browser-redirect-uri", Short: "registered HTTPS console MCP callback URL", Value: "VALUE"}, {Name: "oauth-callback-port", Short: "fixed loopback port; 0 chooses a dynamic port", Value: "VALUE"}, {Name: "oauth-resource", Short: "reviewed HTTPS MCP resource indicator", Value: "VALUE"}, {Name: "oauth-issuer", Short: "reviewed HTTPS provider issuer", Value: "VALUE"}, {Name: "oauth-discovery-url", Short: "explicit HTTPS provider metadata URL", Value: "VALUE"}, {Name: "oauth-guided", Short: "use browser authorization instead of a refresh secret", Bool: true}, {Name: "oauth-authorization-endpoint", Short: "explicit HTTPS browser authorization endpoint", Value: "VALUE"}, {Name: "oauth-scopes", Short: "space-separated OAuth scopes", Value: "VALUE"}, {Name: "oauth-token-endpoint", Short: "explicit HTTPS OAuth token endpoint (managed setup)", Value: "VALUE"}, {Name: "oauth-client-id", Short: "OAuth client ID (managed setup)", Value: "VALUE"}, {Name: "oauth-refresh-secret-ref", Short: "app secret holding initial OAuth refresh token", Value: "VALUE"}, {Name: "oauth-client-secret-ref", Short: "optional app secret for confidential client authentication", Value: "VALUE"}, {Name: "managed", Short: "run a platform-managed observer (setup only)", Bool: true}, {Name: "secret-ref", Short: "app environment secret:NAME for the managed MCP token (setup only)", Value: "VALUE"}, {Name: "baseline", Short: "reviewed format-2 catalog baseline (setup only)", Value: "VALUE"}, {Name: "freshness-seconds", Short: "maximum observation age (setup only)", Value: "VALUE"}, {Name: "token-env", Short: "MCP client token environment variable name (setup/run)", Value: "VALUE"}, {Name: "endpoint", Short: "MCP endpoint path (managed setup/run)", Value: "VALUE"}, {Name: "interval", Short: "catalog check interval (managed setup/run)", Value: "VALUE"}, {Name: "timeout", Short: "per-check read and report deadline", Value: "VALUE"}}}, {Name: "status", Short: "status catalog observer", Flags: []cliFlag{{Name: "app", Short: "HTTP MCP app slug", Value: "VALUE"}, {Name: "role", Short: "reviewed MCP authorization role", Value: "VALUE"}, {Name: "all-roles", Short: "aggregate all configured roles (status only)", Bool: true}, {Name: "oauth-revocation-endpoint", Short: "explicit HTTPS RFC 7009 endpoint", Value: "VALUE"}, {Name: "oauth-revocation-auth-method", Short: "revocation authentication: none, client_secret_basic or client_secret_post", Value: "VALUE"}, {Name: "oauth-profile", Short: "provider profile: generic (default), google or oidc", Value: "VALUE"}, {Name: "oauth-token-auth-method", Short: "none, client_secret_basic or client_secret_post", Value: "VALUE"}, {Name: "oauth-browser-redirect-uri", Short: "registered HTTPS console MCP callback URL", Value: "VALUE"}, {Name: "oauth-callback-port", Short: "fixed loopback port; 0 chooses a dynamic port", Value: "VALUE"}, {Name: "oauth-resource", Short: "reviewed HTTPS MCP resource indicator", Value: "VALUE"}, {Name: "oauth-issuer", Short: "reviewed HTTPS provider issuer", Value: "VALUE"}, {Name: "oauth-discovery-url", Short: "explicit HTTPS provider metadata URL", Value: "VALUE"}, {Name: "oauth-guided", Short: "use browser authorization instead of a refresh secret", Bool: true}, {Name: "oauth-authorization-endpoint", Short: "explicit HTTPS browser authorization endpoint", Value: "VALUE"}, {Name: "oauth-scopes", Short: "space-separated OAuth scopes", Value: "VALUE"}, {Name: "oauth-token-endpoint", Short: "explicit HTTPS OAuth token endpoint (managed setup)", Value: "VALUE"}, {Name: "oauth-client-id", Short: "OAuth client ID (managed setup)", Value: "VALUE"}, {Name: "oauth-refresh-secret-ref", Short: "app secret holding initial OAuth refresh token", Value: "VALUE"}, {Name: "oauth-client-secret-ref", Short: "optional app secret for confidential client authentication", Value: "VALUE"}, {Name: "managed", Short: "run a platform-managed observer (setup only)", Bool: true}, {Name: "secret-ref", Short: "app environment secret:NAME for the managed MCP token (setup only)", Value: "VALUE"}, {Name: "baseline", Short: "reviewed format-2 catalog baseline (setup only)", Value: "VALUE"}, {Name: "freshness-seconds", Short: "maximum observation age (setup only)", Value: "VALUE"}, {Name: "token-env", Short: "MCP client token environment variable name (setup/run)", Value: "VALUE"}, {Name: "endpoint", Short: "MCP endpoint path (managed setup/run)", Value: "VALUE"}, {Name: "interval", Short: "catalog check interval (managed setup/run)", Value: "VALUE"}, {Name: "timeout", Short: "per-check read and report deadline", Value: "VALUE"}}}, {Name: "run", Short: "run catalog observer", Flags: []cliFlag{{Name: "app", Short: "HTTP MCP app slug", Value: "VALUE"}, {Name: "role", Short: "reviewed MCP authorization role", Value: "VALUE"}, {Name: "all-roles", Short: "aggregate all configured roles (status only)", Bool: true}, {Name: "oauth-revocation-endpoint", Short: "explicit HTTPS RFC 7009 endpoint", Value: "VALUE"}, {Name: "oauth-revocation-auth-method", Short: "revocation authentication: none, client_secret_basic or client_secret_post", Value: "VALUE"}, {Name: "oauth-profile", Short: "provider profile: generic (default), google or oidc", Value: "VALUE"}, {Name: "oauth-token-auth-method", Short: "none, client_secret_basic or client_secret_post", Value: "VALUE"}, {Name: "oauth-browser-redirect-uri", Short: "registered HTTPS console MCP callback URL", Value: "VALUE"}, {Name: "oauth-callback-port", Short: "fixed loopback port; 0 chooses a dynamic port", Value: "VALUE"}, {Name: "oauth-resource", Short: "reviewed HTTPS MCP resource indicator", Value: "VALUE"}, {Name: "oauth-issuer", Short: "reviewed HTTPS provider issuer", Value: "VALUE"}, {Name: "oauth-discovery-url", Short: "explicit HTTPS provider metadata URL", Value: "VALUE"}, {Name: "oauth-guided", Short: "use browser authorization instead of a refresh secret", Bool: true}, {Name: "oauth-authorization-endpoint", Short: "explicit HTTPS browser authorization endpoint", Value: "VALUE"}, {Name: "oauth-scopes", Short: "space-separated OAuth scopes", Value: "VALUE"}, {Name: "oauth-token-endpoint", Short: "explicit HTTPS OAuth token endpoint (managed setup)", Value: "VALUE"}, {Name: "oauth-client-id", Short: "OAuth client ID (managed setup)", Value: "VALUE"}, {Name: "oauth-refresh-secret-ref", Short: "app secret holding initial OAuth refresh token", Value: "VALUE"}, {Name: "oauth-client-secret-ref", Short: "optional app secret for confidential client authentication", Value: "VALUE"}, {Name: "managed", Short: "run a platform-managed observer (setup only)", Bool: true}, {Name: "secret-ref", Short: "app environment secret:NAME for the managed MCP token (setup only)", Value: "VALUE"}, {Name: "baseline", Short: "reviewed format-2 catalog baseline (setup only)", Value: "VALUE"}, {Name: "freshness-seconds", Short: "maximum observation age (setup only)", Value: "VALUE"}, {Name: "token-env", Short: "MCP client token environment variable name (setup/run)", Value: "VALUE"}, {Name: "endpoint", Short: "MCP endpoint path (managed setup/run)", Value: "VALUE"}, {Name: "interval", Short: "catalog check interval (managed setup/run)", Value: "VALUE"}, {Name: "timeout", Short: "per-check read and report deadline", Value: "VALUE"}}}, {Name: "pause", Short: "pause catalog observer", Flags: []cliFlag{{Name: "app", Short: "HTTP MCP app slug", Value: "VALUE"}, {Name: "role", Short: "reviewed MCP authorization role", Value: "VALUE"}, {Name: "all-roles", Short: "aggregate all configured roles (status only)", Bool: true}, {Name: "oauth-revocation-endpoint", Short: "explicit HTTPS RFC 7009 endpoint", Value: "VALUE"}, {Name: "oauth-revocation-auth-method", Short: "revocation authentication: none, client_secret_basic or client_secret_post", Value: "VALUE"}, {Name: "oauth-profile", Short: "provider profile: generic (default), google or oidc", Value: "VALUE"}, {Name: "oauth-token-auth-method", Short: "none, client_secret_basic or client_secret_post", Value: "VALUE"}, {Name: "oauth-browser-redirect-uri", Short: "registered HTTPS console MCP callback URL", Value: "VALUE"}, {Name: "oauth-callback-port", Short: "fixed loopback port; 0 chooses a dynamic port", Value: "VALUE"}, {Name: "oauth-resource", Short: "reviewed HTTPS MCP resource indicator", Value: "VALUE"}, {Name: "oauth-issuer", Short: "reviewed HTTPS provider issuer", Value: "VALUE"}, {Name: "oauth-discovery-url", Short: "explicit HTTPS provider metadata URL", Value: "VALUE"}, {Name: "oauth-guided", Short: "use browser authorization instead of a refresh secret", Bool: true}, {Name: "oauth-authorization-endpoint", Short: "explicit HTTPS browser authorization endpoint", Value: "VALUE"}, {Name: "oauth-scopes", Short: "space-separated OAuth scopes", Value: "VALUE"}, {Name: "oauth-token-endpoint", Short: "explicit HTTPS OAuth token endpoint (managed setup)", Value: "VALUE"}, {Name: "oauth-client-id", Short: "OAuth client ID (managed setup)", Value: "VALUE"}, {Name: "oauth-refresh-secret-ref", Short: "app secret holding initial OAuth refresh token", Value: "VALUE"}, {Name: "oauth-client-secret-ref", Short: "optional app secret for confidential client authentication", Value: "VALUE"}, {Name: "managed", Short: "run a platform-managed observer (setup only)", Bool: true}, {Name: "secret-ref", Short: "app environment secret:NAME for the managed MCP token (setup only)", Value: "VALUE"}, {Name: "baseline", Short: "reviewed format-2 catalog baseline (setup only)", Value: "VALUE"}, {Name: "freshness-seconds", Short: "maximum observation age (setup only)", Value: "VALUE"}, {Name: "token-env", Short: "MCP client token environment variable name (setup/run)", Value: "VALUE"}, {Name: "endpoint", Short: "MCP endpoint path (managed setup/run)", Value: "VALUE"}, {Name: "interval", Short: "catalog check interval (managed setup/run)", Value: "VALUE"}, {Name: "timeout", Short: "per-check read and report deadline", Value: "VALUE"}}}, {Name: "resume", Short: "resume catalog observer", Flags: []cliFlag{{Name: "app", Short: "HTTP MCP app slug", Value: "VALUE"}, {Name: "role", Short: "reviewed MCP authorization role", Value: "VALUE"}, {Name: "all-roles", Short: "aggregate all configured roles (status only)", Bool: true}, {Name: "oauth-revocation-endpoint", Short: "explicit HTTPS RFC 7009 endpoint", Value: "VALUE"}, {Name: "oauth-revocation-auth-method", Short: "revocation authentication: none, client_secret_basic or client_secret_post", Value: "VALUE"}, {Name: "oauth-profile", Short: "provider profile: generic (default), google or oidc", Value: "VALUE"}, {Name: "oauth-token-auth-method", Short: "none, client_secret_basic or client_secret_post", Value: "VALUE"}, {Name: "oauth-browser-redirect-uri", Short: "registered HTTPS console MCP callback URL", Value: "VALUE"}, {Name: "oauth-callback-port", Short: "fixed loopback port; 0 chooses a dynamic port", Value: "VALUE"}, {Name: "oauth-resource", Short: "reviewed HTTPS MCP resource indicator", Value: "VALUE"}, {Name: "oauth-issuer", Short: "reviewed HTTPS provider issuer", Value: "VALUE"}, {Name: "oauth-discovery-url", Short: "explicit HTTPS provider metadata URL", Value: "VALUE"}, {Name: "oauth-guided", Short: "use browser authorization instead of a refresh secret", Bool: true}, {Name: "oauth-authorization-endpoint", Short: "explicit HTTPS browser authorization endpoint", Value: "VALUE"}, {Name: "oauth-scopes", Short: "space-separated OAuth scopes", Value: "VALUE"}, {Name: "oauth-token-endpoint", Short: "explicit HTTPS OAuth token endpoint (managed setup)", Value: "VALUE"}, {Name: "oauth-client-id", Short: "OAuth client ID (managed setup)", Value: "VALUE"}, {Name: "oauth-refresh-secret-ref", Short: "app secret holding initial OAuth refresh token", Value: "VALUE"}, {Name: "oauth-client-secret-ref", Short: "optional app secret for confidential client authentication", Value: "VALUE"}, {Name: "managed", Short: "run a platform-managed observer (setup only)", Bool: true}, {Name: "secret-ref", Short: "app environment secret:NAME for the managed MCP token (setup only)", Value: "VALUE"}, {Name: "baseline", Short: "reviewed format-2 catalog baseline (setup only)", Value: "VALUE"}, {Name: "freshness-seconds", Short: "maximum observation age (setup only)", Value: "VALUE"}, {Name: "token-env", Short: "MCP client token environment variable name (setup/run)", Value: "VALUE"}, {Name: "endpoint", Short: "MCP endpoint path (managed setup/run)", Value: "VALUE"}, {Name: "interval", Short: "catalog check interval (managed setup/run)", Value: "VALUE"}, {Name: "timeout", Short: "per-check read and report deadline", Value: "VALUE"}}}, {Name: "restart", Short: "restart catalog observer", Flags: []cliFlag{{Name: "app", Short: "HTTP MCP app slug", Value: "VALUE"}, {Name: "role", Short: "reviewed MCP authorization role", Value: "VALUE"}, {Name: "all-roles", Short: "aggregate all configured roles (status only)", Bool: true}, {Name: "oauth-revocation-endpoint", Short: "explicit HTTPS RFC 7009 endpoint", Value: "VALUE"}, {Name: "oauth-revocation-auth-method", Short: "revocation authentication: none, client_secret_basic or client_secret_post", Value: "VALUE"}, {Name: "oauth-profile", Short: "provider profile: generic (default), google or oidc", Value: "VALUE"}, {Name: "oauth-token-auth-method", Short: "none, client_secret_basic or client_secret_post", Value: "VALUE"}, {Name: "oauth-browser-redirect-uri", Short: "registered HTTPS console MCP callback URL", Value: "VALUE"}, {Name: "oauth-callback-port", Short: "fixed loopback port; 0 chooses a dynamic port", Value: "VALUE"}, {Name: "oauth-resource", Short: "reviewed HTTPS MCP resource indicator", Value: "VALUE"}, {Name: "oauth-issuer", Short: "reviewed HTTPS provider issuer", Value: "VALUE"}, {Name: "oauth-discovery-url", Short: "explicit HTTPS provider metadata URL", Value: "VALUE"}, {Name: "oauth-guided", Short: "use browser authorization instead of a refresh secret", Bool: true}, {Name: "oauth-authorization-endpoint", Short: "explicit HTTPS browser authorization endpoint", Value: "VALUE"}, {Name: "oauth-scopes", Short: "space-separated OAuth scopes", Value: "VALUE"}, {Name: "oauth-token-endpoint", Short: "explicit HTTPS OAuth token endpoint (managed setup)", Value: "VALUE"}, {Name: "oauth-client-id", Short: "OAuth client ID (managed setup)", Value: "VALUE"}, {Name: "oauth-refresh-secret-ref", Short: "app secret holding initial OAuth refresh token", Value: "VALUE"}, {Name: "oauth-client-secret-ref", Short: "optional app secret for confidential client authentication", Value: "VALUE"}, {Name: "managed", Short: "run a platform-managed observer (setup only)", Bool: true}, {Name: "secret-ref", Short: "app environment secret:NAME for the managed MCP token (setup only)", Value: "VALUE"}, {Name: "baseline", Short: "reviewed format-2 catalog baseline (setup only)", Value: "VALUE"}, {Name: "freshness-seconds", Short: "maximum observation age (setup only)", Value: "VALUE"}, {Name: "token-env", Short: "MCP client token environment variable name (setup/run)", Value: "VALUE"}, {Name: "endpoint", Short: "MCP endpoint path (managed setup/run)", Value: "VALUE"}, {Name: "interval", Short: "catalog check interval (managed setup/run)", Value: "VALUE"}, {Name: "timeout", Short: "per-check read and report deadline", Value: "VALUE"}}}, {Name: "stop", Short: "stop catalog observer", Flags: []cliFlag{{Name: "app", Short: "HTTP MCP app slug", Value: "VALUE"}, {Name: "role", Short: "reviewed MCP authorization role", Value: "VALUE"}, {Name: "all-roles", Short: "aggregate all configured roles (status only)", Bool: true}, {Name: "oauth-revocation-endpoint", Short: "explicit HTTPS RFC 7009 endpoint", Value: "VALUE"}, {Name: "oauth-revocation-auth-method", Short: "revocation authentication: none, client_secret_basic or client_secret_post", Value: "VALUE"}, {Name: "oauth-profile", Short: "provider profile: generic (default), google or oidc", Value: "VALUE"}, {Name: "oauth-token-auth-method", Short: "none, client_secret_basic or client_secret_post", Value: "VALUE"}, {Name: "oauth-browser-redirect-uri", Short: "registered HTTPS console MCP callback URL", Value: "VALUE"}, {Name: "oauth-callback-port", Short: "fixed loopback port; 0 chooses a dynamic port", Value: "VALUE"}, {Name: "oauth-resource", Short: "reviewed HTTPS MCP resource indicator", Value: "VALUE"}, {Name: "oauth-issuer", Short: "reviewed HTTPS provider issuer", Value: "VALUE"}, {Name: "oauth-discovery-url", Short: "explicit HTTPS provider metadata URL", Value: "VALUE"}, {Name: "oauth-guided", Short: "use browser authorization instead of a refresh secret", Bool: true}, {Name: "oauth-authorization-endpoint", Short: "explicit HTTPS browser authorization endpoint", Value: "VALUE"}, {Name: "oauth-scopes", Short: "space-separated OAuth scopes", Value: "VALUE"}, {Name: "oauth-token-endpoint", Short: "explicit HTTPS OAuth token endpoint (managed setup)", Value: "VALUE"}, {Name: "oauth-client-id", Short: "OAuth client ID (managed setup)", Value: "VALUE"}, {Name: "oauth-refresh-secret-ref", Short: "app secret holding initial OAuth refresh token", Value: "VALUE"}, {Name: "oauth-client-secret-ref", Short: "optional app secret for confidential client authentication", Value: "VALUE"}, {Name: "managed", Short: "run a platform-managed observer (setup only)", Bool: true}, {Name: "secret-ref", Short: "app environment secret:NAME for the managed MCP token (setup only)", Value: "VALUE"}, {Name: "baseline", Short: "reviewed format-2 catalog baseline (setup only)", Value: "VALUE"}, {Name: "freshness-seconds", Short: "maximum observation age (setup only)", Value: "VALUE"}, {Name: "token-env", Short: "MCP client token environment variable name (setup/run)", Value: "VALUE"}, {Name: "endpoint", Short: "MCP endpoint path (managed setup/run)", Value: "VALUE"}, {Name: "interval", Short: "catalog check interval (managed setup/run)", Value: "VALUE"}, {Name: "timeout", Short: "per-check read and report deadline", Value: "VALUE"}}}, {Name: "connect", Short: "connect catalog observer", Flags: []cliFlag{{Name: "app", Short: "HTTP MCP app slug", Value: "VALUE"}, {Name: "role", Short: "managed OAuth role", Value: "VALUE"}, {Name: "callback-port", Short: "override a dynamic loopback callback port (0\u201365535)", Value: "VALUE"}, {Name: "timeout", Short: "browser authorization deadline", Value: "VALUE"}}}, {Name: "reconnect", Short: "reconnect catalog observer", Flags: []cliFlag{{Name: "app", Short: "HTTP MCP app slug", Value: "VALUE"}, {Name: "role", Short: "managed OAuth role", Value: "VALUE"}, {Name: "callback-port", Short: "override a dynamic loopback callback port (0\u201365535)", Value: "VALUE"}, {Name: "timeout", Short: "browser authorization deadline", Value: "VALUE"}}}, {Name: "disconnect", Short: "disconnect catalog observer", Flags: []cliFlag{{Name: "app", Short: "HTTP MCP app slug", Value: "VALUE"}, {Name: "role", Short: "managed OAuth role", Value: "VALUE"}, {Name: "callback-port", Short: "override a dynamic loopback callback port (0\u201365535)", Value: "VALUE"}, {Name: "timeout", Short: "browser authorization deadline", Value: "VALUE"}}}, {Name: "provider-check", Short: "provider-check catalog observer", Flags: []cliFlag{{Name: "app", Short: "HTTP MCP app slug", Value: "VALUE"}, {Name: "role", Short: "managed OAuth role", Value: "VALUE"}, {Name: "callback-port", Short: "override a dynamic loopback callback port (0\u201365535)", Value: "VALUE"}, {Name: "timeout", Short: "browser authorization deadline", Value: "VALUE"}}}}},
		{Name: "auth", Short: "Turn on gateway-enforced access for a hosted MCP server", Subcommands: []cliSub{
			{Name: "enable", Short: "Write the access mode to gregale-mcp.json and apply its gateway policy", Flags: []cliFlag{
				{Name: "mode", Short: "api-key (consumer keys) or oauth-proxy (a Gregale Auth app)", Value: "MODE", Req: true, ClosedSet: []string{"api-key", "oauth-proxy"}},
				{Name: "app", Short: "existing app that serves the MCP server", Value: "SLUG", Req: true},
				{Name: "path", Short: "MCP source directory (default .)", Value: "DIR"},
				{Name: "scopes", Short: "comma-separated endpoint scopes (api-key default tools; oauth-proxy default openid)", Value: "SCOPES"},
				{Name: "auth-app", Short: "Gregale Auth app that signs callers in (oauth-proxy)", Value: "NAME"},
				{Name: "dry-run", Short: "print the source change and gateway policy without writing either", Bool: true},
			}, Examples: []string{"gregale mcp server auth enable --mode api-key --app my-mcp", "gregale mcp server auth enable --mode oauth-proxy --app my-mcp --auth-app my-auth"}},
		}},
		{Name: "replay", Short: "Compare a zero-traffic candidate with the serving deployment", Notes: []string{"Run it before promotion. Sends discovery, static resource reads and reviewed fixtures only; tools run only when named with --allow-tool. Captures no production traffic and changes nothing."}, Flags: []cliFlag{
			{Name: "app", Short: "app slug", Value: "SLUG", Req: true},
			{Name: "candidate", Short: "candidate deployment UUID with zero traffic", Value: "UUID", Req: true},
			{Name: "path", Short: "MCP source directory (default .)", Value: "DIR"},
			{Name: "token-env", Short: "environment variable holding a client credential for both deployments", Value: "ENV"},
			{Name: "fixtures", Short: "reviewed fixture JSON for prompts and allowed tool calls", Value: "FILE"},
			{Name: "allow-tool", Short: "tool whose fixtures may run on both deployments; repeatable", Value: "NAME"},
			{Name: "runs", Short: "times to send each probe (1-5, default 3)", Value: "N"},
			{Name: "timeout", Short: "overall deadline (default 2m)", Value: "DURATION"},
		}, Examples: []string{"gregale mcp server replay --app my-mcp --candidate <uuid> --token-env MCP_TOKEN", "gregale mcp server replay --app my-mcp --candidate <uuid> --fixtures fixtures.json --allow-tool search"}},
		{Name: "insights", Short: "Show per-tool calls, failures, mismatches and estimated cost", Notes: []string{"Covers the last hour. Cost is an upper bound at the overage rate; usage inside the plan's included GB-hours costs nothing extra."}, Flags: []cliFlag{
			{Name: "app", Short: "app slug", Value: "SLUG", Req: true},
			{Name: "timeout", Short: "API deadline (default 30s)", Value: "DURATION"},
		}, Examples: []string{"gregale mcp server insights --app my-mcp", "gregale mcp server insights --app my-mcp --json"}},
		{Name: "stats", Short: "Show a sold server's customers, revenue and tools", Notes: []string{
			"Lists the customers near their limit too.",
			"Months are UTC calendar months; the current month is to date and its revenue is an estimate. Billed revenue is finalized statements before credits; a closed month not yet finalized shows its draft statements as an estimate.",
			"Needs API monetization on the account.",
		}, Flags: []cliFlag{
			{Name: "app", Short: "app slug", Value: "SLUG", Req: true},
			{Name: "months", Short: "calendar months to read, 1-12 (default 1: this month)", Value: "N"},
		}, Examples: []string{"gregale mcp server stats --app my-mcp", "gregale mcp server stats --app my-mcp --months 6 --json"}},
		{Name: "uptime", Short: "Show a sold server's availability, errors and latency", Notes: []string{
			"Computed from your consumers' real calls; Gregale sends no probes, so an idle server shows no calls.",
			"Refusals the gateway authored (auth, limits, spend caps) are not errors. Availability counts only failures before your server answered; errors also count the 5xx it returned.",
			"Days are UTC; today is to date. A day with under 20 calls shows - instead of percentages.",
			"Needs API monetization on the account.",
		}, Flags: []cliFlag{
			{Name: "app", Short: "app slug", Value: "SLUG", Req: true},
			{Name: "days", Short: "UTC days to read, 1-90 (default 7)", Value: "N"},
		}, Examples: []string{"gregale mcp server uptime get --app my-mcp", "gregale mcp server uptime get --app my-mcp --days 30 --json"}},
		{Name: "email", Short: "Turn Gregale's email to a sold server's consumers on or off", Notes: []string{
			"When on, consumers get one email when a production deploy breaks or removes tools, at most one a day each.",
			"Only addresses the consumer's OAuth issuer verified are mailed; every email has an unsubscribe link. Webhooks still fire.",
			"Needs sign-up set up for the app (gregale api consumer signup set), and API monetization on the account.",
		}, Subcommands: []cliSub{
			{Name: "get", Short: "Show whether consumer email is on", Flags: []cliFlag{
				{Name: "app", Short: "app slug", Value: "SLUG", Req: true},
			}, Examples: []string{"gregale mcp server email get --app my-mcp"}},
			{Name: "set", Short: "Turn consumer email on or off", Positionals: []string{"on|off"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Value: "SLUG", Req: true},
			}, Examples: []string{"gregale mcp server email set --app my-mcp on"}},
		}},
		{Name: "keys", Short: "Issue, list and revoke consumer keys for an api-key MCP server", Subcommands: []cliSub{
			{Name: "create", Short: "Create a consumer key with mcp: scopes", Notes: []string{"Scopes default to the endpoint scopes in gregale-mcp.json."}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Value: "SLUG", Req: true},
				{Name: "name", Short: "key name", Value: "NAME", Req: true},
				{Name: "consumer", Short: "existing API consumer ID", Value: "ID"},
				{Name: "new-consumer", Short: "create an API consumer with this name", Value: "NAME"},
				{Name: "scopes", Short: "comma-separated MCP scopes without the mcp: prefix", Value: "SCOPES"},
				{Name: "tools", Short: "tools the key may call; grants their scopes from gregale-mcp.json", Value: "TOOLS"},
				{Name: "expires", Short: "key expiry, RFC3339", Value: "TIME"},
				{Name: "path", Short: "MCP source directory (default .)", Value: "DIR"},
				{Name: "timeout", Short: "API deadline (default 30s)", Value: "DURATION"},
			}, Examples: []string{"gregale mcp server keys create --app my-mcp --new-consumer acme --name prod", "gregale mcp server keys create --app my-mcp --consumer <id> --name ci --scopes tools,admin", "gregale mcp server keys create --app my-mcp --consumer <id> --name reader --tools search,fetch"}},
			{Name: "list", Short: "List a consumer's MCP keys", Flags: []cliFlag{
				{Name: "app", Short: "app slug", Value: "SLUG", Req: true},
				{Name: "consumer", Short: "API consumer ID", Value: "ID", Req: true},
				{Name: "timeout", Short: "API deadline (default 30s)", Value: "DURATION"},
			}},
			{Name: "revoke", Short: "Revoke an MCP key", Flags: []cliFlag{
				{Name: "app", Short: "app slug", Value: "SLUG", Req: true},
				{Name: "consumer", Short: "API consumer ID", Value: "ID", Req: true},
				{Name: "key", Short: "key ID", Value: "ID", Req: true},
				{Name: "timeout", Short: "API deadline (default 30s)", Value: "DURATION"},
			}},
		}},
		{Name: "credentials", Short: "Ask each consumer for their own upstream API key, sealed per call", Notes: []string{
			"A declared credential reaches the app as the Gregale-Credential-<name> request header (or a fetch ticket with --delivery fetch). Neither you nor the gateway can read a value.",
			"A call missing a required credential is refused before the app wakes, unbilled, with a link where the consumer sets it.",
			"Consumers run set, unset and status with their consumer key in GREGALE_CONSUMER_KEY; set reads the value from stdin or a prompt.",
		}, Subcommands: []cliSub{
			{Name: "declare", Short: "Declare or change a credential consumers supply", Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Value: "SLUG", Req: true},
				{Name: "label", Short: "what consumers see", Value: "LABEL", Req: true},
				{Name: "help-url", Short: "https page where consumers create it", Value: "URL"},
				{Name: "pattern", Short: "regular expression a value must match", Value: "REGEX"},
				{Name: "optional", Short: "let calls through without it"},
				{Name: "delivery", Short: "header (default) or fetch", Value: "MODE"},
				{Name: "timeout", Short: "API deadline (default 30s)", Value: "DURATION"},
			}, Examples: []string{"gregale mcp server credentials declare --app my-mcp github_token --label \"GitHub token\" --help-url https://github.com/settings/tokens --pattern '^gh[ps]_'"}},
			{Name: "list", Short: "List declared credentials and how many consumers set each", Flags: []cliFlag{
				{Name: "app", Short: "app slug", Value: "SLUG", Req: true},
				{Name: "timeout", Short: "API deadline (default 30s)", Value: "DURATION"},
			}},
			{Name: "remove", Short: "Remove a credential and every consumer's value", Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Value: "SLUG", Req: true},
				{Name: "timeout", Short: "API deadline (default 30s)", Value: "DURATION"},
			}},
			{Name: "set", Short: "Store your own value (consumer key in GREGALE_CONSUMER_KEY)", Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Value: "SLUG", Req: true},
				{Name: "timeout", Short: "API deadline (default 30s)", Value: "DURATION"},
			}, Examples: []string{"printf %s \"$GITHUB_TOKEN\" | gregale mcp server credentials set --app my-mcp github_token"}},
			{Name: "unset", Short: "Remove your value", Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Value: "SLUG", Req: true},
				{Name: "timeout", Short: "API deadline (default 30s)", Value: "DURATION"},
			}},
			{Name: "status", Short: "Show which credentials you set, and the page link", Flags: []cliFlag{
				{Name: "app", Short: "app slug", Value: "SLUG", Req: true},
				{Name: "timeout", Short: "API deadline (default 30s)", Value: "DURATION"},
			}},
		}},
		{Name: "team", Short: "Share one subscription with your team", Notes: []string{
			"Members share the plan's usage; the plan sets how many seats a team has. Owner and admins invite, remove and cap members; a member may leave.",
			"Removing a member revokes their keys at once. list prints a one-hour link to the hosted team page for owner and admins.",
		}, Subcommands: []cliSub{
			{Name: "list", Short: "List members and seats", Flags: []cliFlag{
				{Name: "app", Short: "app slug", Value: "SLUG", Req: true},
				{Name: "all", Short: "include removed members"},
				{Name: "timeout", Short: "API deadline (default 30s)", Value: "DURATION"},
			}},
			{Name: "invite", Short: "Invite an address; prints the join link", Positionals: []string{"<email>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Value: "SLUG", Req: true},
				{Name: "role", Short: "admin or member (default member)", Value: "ROLE", ClosedSet: []string{"admin", "member"}},
				{Name: "timeout", Short: "API deadline (default 30s)", Value: "DURATION"},
			}, Examples: []string{"GREGALE_CONSUMER_KEY=ck_... gregale mcp server team invite --app my-mcp ada@example.com --role admin"}},
			{Name: "remove", Short: "Remove a member or cancel an invite; revokes their keys", Positionals: []string{"<member-id>"}, Flags: []cliFlag{{Name: "app", Short: "app slug", Value: "SLUG", Req: true}, {Name: "timeout", Short: "API deadline (default 30s)", Value: "DURATION"}}},
			{Name: "role", Short: "Make a member an admin or a member", Positionals: []string{"<member-id>", "<admin|member>"}, Flags: []cliFlag{{Name: "app", Short: "app slug", Value: "SLUG", Req: true}, {Name: "timeout", Short: "API deadline (default 30s)", Value: "DURATION"}}},
			{Name: "cap", Short: "Cap a member's units per month inside the shared pool (0 for none)", Positionals: []string{"<member-id>", "<units>"}, Flags: []cliFlag{{Name: "app", Short: "app slug", Value: "SLUG", Req: true}, {Name: "timeout", Short: "API deadline (default 30s)", Value: "DURATION"}}},
			{Name: "transfer", Short: "Make another active member the owner (owner only)", Positionals: []string{"<member-id>"}, Flags: []cliFlag{{Name: "app", Short: "app slug", Value: "SLUG", Req: true}, {Name: "timeout", Short: "API deadline (default 30s)", Value: "DURATION"}}},
			{Name: "usage", Short: "Show each member's share of the pool", Flags: []cliFlag{
				{Name: "app", Short: "app slug", Value: "SLUG", Req: true},
				{Name: "months", Short: "whole UTC months, the current one included (default 1, max 12)", Value: "N"},
				{Name: "timeout", Short: "API deadline (default 30s)", Value: "DURATION"},
			}},
		}},
		{Name: "listing", Short: "Publish a sold server's public page with plans and install links", Subcommands: []cliSub{
			{Name: "publish", Short: "List the live server's tools and publish or refresh the page", Notes: []string{
				"Republish after changing tools: the page shows the tools as of the last publish. A republish keeps the title, summary, registry name, usage and status settings unless you pass them; --summary \"\" clears the summary and --show-usage=false hides the count.",
				"--show-status puts the server's last 30 days of availability, errors and p50/p95 latency, a 90-day daily strip and any open readiness incident on the page. It comes from customers' real calls, never call counts; days under 20 calls show no percentage. Needs the server status release.",
				"The app needs sign-up set up (gregale api consumer signup set) and API monetization on the account.",
				"Publishing also stores the tools as a contract: a production deploy that removes a tool or narrows its input is refused until gregale mcp server contract allow records why. A server that checks credentials itself needs --probe-secret naming an app secret with a bearer token.",
				"Publishing scans the tools for prompt injection; high-severity findings refuse the publish unless --scan-review says why they are safe. The page shows the scan result.",
				"--checks stores example calls with expected results (gregale-mcp.tests.json format, up to 20) that every production deploy must pass, however it is deployed. Tool checks may call only tools that declare readOnlyHint; results match as a JSON subset unless a check sets \"match\": \"exact\". The checks run against the live server before they are published; a republish without --checks keeps them.",
			}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Value: "SLUG", Req: true},
				{Name: "title", Short: "page title (default the app slug)", Value: "TEXT"},
				{Name: "summary", Short: "one or two sentences on what the server does", Value: "TEXT"},
				{Name: "registry-name", Short: "MCP registry name, such as io.github.<user>/<server>; serves server.json", Value: "NAME"},
				{Name: "show-usage", Short: "show the open customer count on the page"},
				{Name: "show-status", Short: "show availability, errors and latency from real calls on the page"},
				{Name: "probe-secret", Short: "app secret with a bearer token the deploy gate sends to list a candidate's tools", Value: "NAME"},
				{Name: "scan-review", Short: "why high-severity tool scan findings are safe (audited)", Value: "TEXT"},
				{Name: "checks", Short: "behavior checks file every production deploy must pass", Value: "PATH"},
				{Name: "drop-checks", Short: "remove the listing's behavior checks", Bool: true},
				{Name: "token-env", Short: "environment variable holding a client credential for a gateway-auth server", Value: "ENV"},
				{Name: "path", Short: "MCP source directory (default .)", Value: "DIR"},
			}, Examples: []string{"gregale mcp server listing publish --app my-mcp --title \"Web search\" --summary \"Search the web from your agent.\"", "gregale mcp server listing publish --app my-mcp --registry-name io.github.acme/search --token-env MCP_TOKEN"}},
			{Name: "get", Short: "Show the published listing", Flags: []cliFlag{{Name: "app", Short: "app slug", Value: "SLUG", Req: true}}},
			{Name: "delete", Short: "Unpublish: take the page down", Flags: []cliFlag{{Name: "app", Short: "app slug", Value: "SLUG", Req: true}}},
			{Name: "export", Short: "Print the MCP registry server.json to submit with mcp-publisher", Flags: []cliFlag{{Name: "app", Short: "app slug", Value: "SLUG", Req: true}}},
		}},
		{Name: "contract", Short: "Show a listed server's tool contract and allow breaking deploys", Subcommands: []cliSub{
			{Name: "show", Short: "Show the contract, recent deploy checks and open overrides", Flags: []cliFlag{{Name: "app", Short: "app slug", Value: "SLUG", Req: true}}},
			{Name: "allow", Short: "Let the next flagged production deploy ship", Notes: []string{
				"Flagged means breaking, flagged by the scan, or failing a behavior check.",
				"Customers get the mcp.contract.changed webhook and see the change on the listing page once it is live.",
				"Use it before a git push or gregale deploy; gregale mcp server deploy --allow-breaking --reason does both.",
			}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Value: "SLUG", Req: true},
				{Name: "reason", Short: "why tools may break or flagged tool text is safe (audited)", Value: "TEXT", Req: true},
				{Name: "expires", Short: "how long the override stays usable (default 1h, at most 24h)", Value: "DURATION"},
				{Name: "tool-scan", Short: "admit new high tool scan findings instead of a breaking change", Bool: true},
				{Name: "behavior", Short: "admit failed behavior checks instead of a breaking change", Bool: true},
			}, Examples: []string{"gregale mcp server contract allow --app my-mcp --reason \"rename search to web_search\"", "gregale mcp server contract allow --app my-mcp --tool-scan --reason \"'ignore previous' quotes a user query\"", "gregale mcp server contract allow --app my-mcp --behavior --reason \"search now ranks by date\""}},
		}},
		{Name: "access", Short: "Audit MCP access-policy drift and admission evidence", Subcommands: []cliSub{{Name: "audit", Short: "Compare source and role policy with stored account gateway rules", Flags: []cliFlag{
			{Name: "app", Short: "MCP application slug", Value: "SLUG", Req: true},
			{Name: "path", Short: "reviewed source directory (default .)", Value: "DIR"},
			{Name: "auth-placement", Short: "explicit authentication placement", Value: "PLACEMENT", Req: true, ClosedSet: []string{"gateway", "guest-only"}},
			{Name: "algorithms", Short: "reviewed gateway algorithms (default RS256,ES256)", Value: "LIST"},
			{Name: "release-policy", Short: "optional confined role baselines and exclusions; tokens are not read", Value: "PATH"},
			{Name: "timeout", Short: "overall audit deadline (default 30s, at most 2m)", Value: "DURATION"},
		}, Examples: []string{"gregale mcp server access audit --app my-mcp --path ./my-mcp --auth-placement gateway --json", "gregale mcp server access audit --app my-mcp --auth-placement guest-only --release-policy release.json"}}, {Name: "history", Short: "history MCP access evidence", Flags: []cliFlag{{Name: "deployment", Short: "deployment id to inspect (promotion or recovery target)", Value: "VALUE"}, {Name: "limit", Short: "MCP receipts per page, 1\u201350", Value: "VALUE"}, {Name: "cursor", Short: "next cursor from a previous page", Value: "VALUE"}, {Name: "outcome", Short: "filter accepted or rejected receipts", Value: "VALUE"}, {Name: "evidence", Short: "inspect an exact evidence UUID instead of deployment history", Value: "VALUE"}, {Name: "timeout", Short: "overall read deadline, at most 2m", Value: "VALUE"}}}, {Name: "explain", Short: "explain MCP access evidence", Flags: []cliFlag{{Name: "evidence", Short: "retained admission evidence UUID", Value: "VALUE"}, {Name: "app", Short: "optional application slug for current convergence", Value: "VALUE"}, {Name: "timeout", Short: "overall read deadline, at most 2m", Value: "VALUE"}}}}},
		{Name: "health", Short: "Inspect account MCP connection health", Flags: []cliFlag{{Name: "app", Short: "optional app filter", Value: "SLUG"}, {Name: "offset", Short: "issue page offset", Value: "N"}, {Name: "timeout", Short: "API deadline", Value: "DURATION"}}},
		{Name: "diagnostics", Short: "Summarize retained MCP transport failures", Flags: []cliFlag{{Name: "app", Short: "app slug", Value: "SLUG", Req: true}, {Name: "route", Short: "retained route label", Value: "PATH"}, {Name: "since", Short: "telemetry window", Value: "DURATION"}, {Name: "cursor", Short: "next page cursor", Value: "CURSOR"}, {Name: "limit", Short: "rows per page", Value: "N"}, {Name: "timeout", Short: "API deadline", Value: "DURATION"}}},
		{Name: "validate", Short: "Validate MCP protocol and catalog compatibility", Flags: []cliFlag{{Name: "url", Short: "MCP endpoint", Value: "URL", Req: true}, {Name: "app", Short: "optional app for exact-instance probes", Value: "SLUG"}, {Name: "deployment", Short: "deployment to qualify", Value: "ID"}, {Name: "endpoint-path", Short: "configured MCP path", Value: "PATH"}, {Name: "token-env", Short: "MCP token environment variable", Value: "ENV"}, {Name: "protocol-version", Short: "selected protocol version", Value: "VERSION"}, {Name: "timeout", Short: "overall deadline", Value: "DURATION"}}},
		{Name: "test", Short: "Run reviewed MCP application smoke fixtures", Flags: []cliFlag{{Name: "url", Short: "MCP endpoint", Value: "URL", Req: true}, {Name: "fixtures", Short: "fixture JSON file", Value: "PATH"}, {Name: "token-env", Short: "MCP token environment variable", Value: "ENV"}, {Name: "allow-tool-execution", Short: "execute reviewed tool fixtures once", Bool: true}, {Name: "timeout", Short: "overall deadline", Value: "DURATION"}}},
		{Name: "retirements", Short: "Inspect and recover durable OAuth grant retirement", Subcommands: []cliSub{
			{Name: "list", Short: "List retirement history", Flags: []cliFlag{{Name: "offset", Short: "history page offset", Value: "N"}, {Name: "timeout", Short: "API deadline", Value: "DURATION"}}},
			{Name: "retry", Short: "Retry provider retirement", Flags: []cliFlag{{Name: "id", Short: "retirement UUID", Value: "ID", Req: true}, {Name: "allow-active-grant-revocation", Short: "allow active grant revocation", Bool: true}, {Name: "timeout", Short: "API deadline", Value: "DURATION"}}},
			{Name: "acknowledge-manual", Short: "Acknowledge manual provider cleanup", Flags: []cliFlag{{Name: "id", Short: "retirement UUID", Value: "ID", Req: true}, {Name: "timeout", Short: "API deadline", Value: "DURATION"}}},
		}},
		{Name: "deploy", Short: "Pin the candidate catalog, verify MCP discovery and promote", Flags: []cliFlag{{Name: "path", Short: "source directory (default .)", Value: "DIR"}, {Name: "name", Short: "app slug", Value: "SLUG", Req: true}, {Name: "size", Short: "app RAM/CPU resource size", Value: "SIZE", ClosedSet: []string{"micro", "small", "medium", "large", "xlarge"}}, {Name: "profile", Short: "deprecated: use --size", Value: "SIZE"}, {Name: "token-env", Short: "client token for external OAuth verification", Value: "ENV"}, {Name: "secrets-file", Short: "sealed app secrets", Value: "PATH"}, {Name: "release-policy", Short: "role-specific catalog baselines to verify before promotion", Value: "PATH"}, {Name: "validate-url", Short: "pre-upload compatibility gate endpoint", Value: "URL"}, {Name: "fixtures", Short: "candidate smoke fixtures", Value: "PATH"}, {Name: "allow-tool-execution", Short: "execute reviewed tool fixtures once", Bool: true}, {Name: "access-audit", Short: "optional stored-policy gate with gateway or guest-only placement", Value: "PLACEMENT", ClosedSet: []string{"gateway", "guest-only"}}, {Name: "access-audit-algorithms", Short: "reviewed gateway algorithms for --access-audit (default RS256,ES256)", Value: "LIST"}, {Name: "idempotency-key", Short: "retry identity printed by a failed submission", Value: "KEY"}, {Name: "expected-serving-deployment", Short: "reviewed serving deployment; empty requires no serving release", Value: "ID"}, {Name: "expected-app-id", Short: "reviewed immutable app identity", Value: "ID"}, {Name: "require-catalog-pin", Short: "require candidate catalog integrity support", Bool: true}, {Name: "publication-id", Short: "native private publication requiring owner-approved platform tests", Value: "SHA256"}, {Name: "require-reviewed-tools", Short: "require runtime tools to match configured tool_scopes before fixtures and promotion", Bool: true}, {Name: "mcp-task-migration-override", Short: "allow this deployment to replace incompatible MCP task workers once", Bool: true}, {Name: "allow-breaking", Short: "let this deploy break the listing's tool contract (audited; needs --reason)", Bool: true}, {Name: "accept-scan-findings", Short: "ship despite new high tool scan findings (audited; needs --reason)", Bool: true}, {Name: "accept-behavior-change", Short: "ship despite failed listing behavior checks (audited; needs --reason)", Bool: true}, {Name: "reason", Short: "why tools may break, flagged tool text is safe or results may change", Value: "TEXT"}, {Name: "timeout", Short: "deployment and verification wait timeout in seconds (default 1200)", Value: "SECONDS"}, {Name: "replay", Short: "compare the candidate with the serving deployment (discovery, static resources, prompt fixtures) and refuse promotion on a breaking change or a new error", Bool: true}}, Examples: []string{"gregale mcp server deploy --path ./my-mcp --name my-mcp --size small"}},
		{Name: "overview", Short: "Inspect replicas, Task workers, observers and promotion holds", Flags: []cliFlag{
			{Name: "app", Short: "serving HTTP MCP application", Value: "SLUG", Req: true},
			{Name: "worker-app", Short: "optional separate durable Task worker application", Value: "SLUG"},
			{Name: "observer-app", Short: "observer to inspect (defaults to worker scaling link)", Value: "SLUG"},
			{Name: "endpoint", Short: "literal MCP endpoint path (default /mcp)", Value: "PATH"},
			{Name: "token-env", Short: "MCP bearer token environment variable", Value: "ENV"},
			{Name: "release-policy", Short: "role-specific reviewed catalog baselines", Value: "PATH"},
			{Name: "timeout", Short: "overall inspection deadline (default 30s, at most 2m)", Value: "DURATION"},
		}, Examples: []string{"gregale mcp server overview --app my-mcp", "gregale mcp server overview --app reports-web --worker-app reports-worker --observer-app reports-observer --json", "gregale mcp server overview --app my-mcp --release-policy release.json"}},
		{Name: "status", Short: "Qualify serving replicas and watch health or catalog changes", Flags: []cliFlag{
			{Name: "app", Short: "Gregale MCP app slug", Value: "SLUG", Req: true},
			{Name: "endpoint", Short: "literal MCP endpoint path (default /mcp)", Value: "PATH"},
			{Name: "token-env", Short: "MCP client bearer token environment variable", Value: "ENV"},
			{Name: "release-policy", Short: "role-specific catalog baselines and token environments", Value: "PATH"},
			{Name: "timeout", Short: "overall replica qualification deadline (default 10s)", Value: "DURATION"},
			{Name: "watch", Short: "poll until interrupted and report status changes", Bool: true},
			{Name: "interval", Short: "poll interval with --watch (default 30s)", Value: "DURATION"},
		}, Examples: []string{"gregale mcp server status --app my-mcp", "gregale mcp server status --app my-mcp --token-env MCP_READER_TOKEN", "gregale mcp server status --app my-mcp --release-policy release.json --json", "gregale mcp server status --app my-mcp --follow --interval 15s --json"}},
		{Name: "doctor", Short: "Check discovery, Origin rejection, compatibility and streaming", Notes: []string{"The streaming check is optional."}, Positionals: []string{"[<app>]"}, Flags: append(append([]cliFlag{}, remote...),
			cliFlag{Name: "stack", Short: "check hosting overview and reviewed OAuth configuration", Bool: true},
			cliFlag{Name: "hosting", Short: "run the existing Task hosting doctor", Bool: true},
			cliFlag{Name: "path", Short: "source configuration directory (with --stack)", Value: "DIR"},
			cliFlag{Name: "worker-app", Short: "distinct Task worker app (with --stack)", Value: "SLUG"},
			cliFlag{Name: "observer-app", Short: "observer app (with --stack)", Value: "SLUG"},
			cliFlag{Name: "release-policy", Short: "reviewed role catalog baselines (with --stack)", Value: "PATH"},
		), Examples: []string{"gregale mcp server doctor --app my-mcp --legacy --stream-tool stream_demo", "gregale mcp server doctor --stack --app reports-web --worker-app reports-worker --path ./reports/web --json"}},
		{Name: "tools", Short: "Discover tool schemas without invoking tools", Positionals: []string{"[<app>]"}, Flags: remote, Examples: []string{"gregale mcp client tools --app my-mcp"}},
		{Name: "resources", Short: "Discover resource and template definitions without reading contents", Positionals: []string{"[<app>]"}, Flags: remote, Examples: []string{"gregale mcp client resources --app my-mcp"}},
		{Name: "resource-read", Short: "Read one explicitly selected resource URI", Positionals: []string{"[<app>]"}, Flags: remote, Examples: []string{"gregale mcp client read --app my-mcp --uri 'file:///reports/current'"}},
		{Name: "resource-watch", Short: "Watch a resource for content updates or a Task receipt for status", Flags: []cliFlag{
			{Name: "url", Short: "full MCP endpoint URL", Value: "URL"},
			{Name: "app", Short: "resolve a Gregale app's public endpoint", Value: "SLUG"},
			{Name: "endpoint", Short: "endpoint path with --app (default /mcp)", Value: "PATH"},
			{Name: "token-env", Short: "environment variable containing an MCP client token", Value: "ENV"},
			{Name: "uri", Short: "resource URI to read and watch", Value: "URI"},
			{Name: "task-receipt", Short: "private Task receipt for a metadata-only watch (repeatable)", Value: "FILE"},
			{Name: "interval", Short: "poll and stream reconciliation interval (default 30s)", Value: "DURATION"},
		}, Examples: []string{"gregale mcp client watch --app my-mcp --uri 'file:///reports/current'", "gregale mcp client watch --app my-mcp --token-env MCP_TOKEN --task-receipt ./task.json"}},
		{Name: "prompts", Short: "Discover prompt definitions without rendering them", Positionals: []string{"[<slug>]"}, Flags: remote, Examples: []string{"gregale mcp client prompts --app my-mcp"}},
		{Name: "prompt-get", Short: "Render one explicitly selected prompt", Positionals: []string{"[<slug>]"}, Flags: remote, Examples: []string{`gregale mcp client render --app my-mcp --prompt summarize --arguments '{"text":"weekly report"}'`}},
		{Name: "complete", Short: "Request bounded suggestions for a prompt or resource-template argument", Flags: completionFlags, Examples: []string{"gregale mcp client complete --app my-mcp --prompt summarize --argument style --value exec", "gregale mcp client complete --app my-mcp --resource-template 'customer://records/{recordId}' --argument recordId --value example-"}},
		{Name: "call", Short: "Execute one discovered tool; opt in to input requests or durable tasks", Positionals: []string{"[<slug>]"}, Flags: callFlags, Examples: []string{`gregale mcp client call --app my-mcp --tool add --arguments '{"a":7,"b":5}'`, `gregale mcp client call --app my-mcp --tool report_preview --wait`, `gregale mcp client call --app my-mcp --tool report_preview --tasks`}},
		{Name: "task-group-status", Short: "Read the current status of a saved Node SDK Task group", Flags: []cliFlag{
			{Name: "url", Short: "MCP endpoint URL used to save the group", Value: "URL", Req: true},
			{Name: "token-env", Short: "environment variable containing a current MCP client token", Value: "ENV", Req: true},
			{Name: "group", Short: "private group directory saved by the Node SDK", Value: "DIR", Req: true},
			{Name: "include-results", Short: "include retained results and execution errors", Bool: true},
			{Name: "timeout", Short: "total Task read deadline (default 30s)", Value: "DURATION"},
		}, Examples: []string{"gregale mcp client group status --url https://reports.example.com/mcp --token-env MCP_TOKEN --group ./reports"}},
		{Name: "task-group-stop", Short: "Stop a saved Node SDK Task group and request cancellation", Flags: []cliFlag{
			{Name: "url", Short: "MCP endpoint URL used to save the group", Value: "URL", Req: true},
			{Name: "token-env", Short: "environment variable containing a current MCP client token", Value: "ENV", Req: true},
			{Name: "group", Short: "private group directory saved by the Node SDK", Value: "DIR", Req: true},
			{Name: "timeout", Short: "total group stop deadline (default 30s)", Value: "DURATION"},
		}, Examples: []string{"gregale mcp client group stop --url https://reports.example.com/mcp --token-env MCP_TOKEN --group ./reports"}},
		{Name: "task-group-watch", Short: "Stream status changes of a saved Node SDK Task group", Flags: []cliFlag{
			{Name: "url", Short: "MCP endpoint URL used to save the group", Value: "URL", Req: true},
			{Name: "token-env", Short: "environment variable containing a current MCP client token", Value: "ENV", Req: true},
			{Name: "group", Short: "private group directory saved by the Node SDK", Value: "DIR", Req: true},
			{Name: "interval", Short: "polling interval when a stream is unavailable (default 2s)", Value: "DURATION"},
			{Name: "timeout", Short: "total group watch deadline (default 2m)", Value: "DURATION"},
			{Name: "resume", Short: "skip updates acknowledged from the CLI or Node SDK", Bool: true},
		}, Examples: []string{"gregale mcp client group watch --url https://reports.example.com/mcp --token-env MCP_TOKEN --group ./reports"}},
		{Name: "task-group-ack", Short: "Acknowledge a handled update in a saved Task group", Flags: []cliFlag{
			{Name: "group", Short: "private group directory saved by the Node SDK", Value: "DIR", Req: true},
			{Name: "update-id", Short: "updateId from a Task group watch event", Value: "ID", Req: true},
		}, Examples: []string{"gregale mcp client group ack --group ./reports --update-id UPDATE_ID"}},
		{Name: "task-group-submit", Short: "Submit or continue a recoverable group of owner-bound Tasks", Flags: []cliFlag{
			{Name: "url", Short: "MCP endpoint URL for the group", Value: "URL", Req: true},
			{Name: "token-env", Short: "environment variable containing a current MCP client token", Value: "ENV", Req: true},
			{Name: "group", Short: "private interoperable Task group directory", Value: "DIR", Req: true},
			{Name: "plan", Short: "JSON file with the original tool calls in order", Value: "FILE", Req: true},
			{Name: "retry-unconfirmed", Short: "retry recorded submissions after a Task-not-found lookup", Bool: true},
			{Name: "timeout", Short: "total group submission deadline (default 30s)", Value: "DURATION"},
		}, Examples: []string{"gregale mcp client group submit --url https://reports.example.com/mcp --token-env MCP_TOKEN --group ./reports --plan ./calls.json"}},
		{Name: "task-group-review", Short: "Export private reviewed-input templates for paused Task group members", Flags: []cliFlag{
			{Name: "url", Short: "MCP endpoint URL used to save the group", Value: "URL", Req: true},
			{Name: "token-env", Short: "environment variable containing a current MCP client token", Value: "ENV", Req: true},
			{Name: "group", Short: "private interoperable Task group directory", Value: "DIR", Req: true},
			{Name: "out-dir", Short: "private directory for new reviewed-input templates", Value: "DIR", Req: true},
			{Name: "timeout", Short: "total group review deadline (default 30s)", Value: "DURATION"},
		}, Examples: []string{"gregale mcp client group review --url https://reports.example.com/mcp --token-env MCP_TOKEN --group ./reports --out-dir ./reviews"}},
		{Name: "task-group-respond", Short: "Apply selected reviewed inputs to Tasks in a saved group", Flags: []cliFlag{
			{Name: "url", Short: "MCP endpoint URL used to save the group", Value: "URL", Req: true},
			{Name: "token-env", Short: "environment variable containing a current MCP client token", Value: "ENV", Req: true},
			{Name: "group", Short: "private interoperable Task group directory", Value: "DIR", Req: true},
			{Name: "reviewed-input-file", Short: "private completed review file (repeatable)", Value: "FILE", Req: true, Repeatable: true},
			{Name: "timeout", Short: "total group response deadline (default 30s)", Value: "DURATION"},
		}, Examples: []string{"gregale mcp client group respond --url https://reports.example.com/mcp --token-env MCP_TOKEN --group ./reports --reviewed-input-file ./reviews/member-0-input.json --reviewed-input-file ./reviews/member-2-input.json"}},
		{Name: "task-inbox", Short: "List your retained Task metadata on a server", Flags: taskInboxFlags, Examples: []string{"gregale mcp client inbox --app my-mcp --token-env MCP_TOKEN --status input_required", "gregale mcp client inbox --app my-mcp --token-env MCP_TOKEN --status input_required --watch"}},
		{Name: "task-get", Short: "Read the status or result of a previously returned task handle", Positionals: []string{"[<slug>]"}, Flags: taskStatusFlags, Examples: []string{"gregale mcp client status --app my-mcp --task-id 786512e2-9e0d-44bd-8f29-789f320fe840"}},
		{Name: "task-wait", Short: "Resume waiting for a task to finish", Positionals: []string{"[<slug>]"}, Flags: taskWaitFlags, Examples: []string{"gregale mcp client wait --app my-mcp --task-id 786512e2-9e0d-44bd-8f29-789f320fe840", "gregale mcp client wait --app my-mcp --task-id 786512e2-9e0d-44bd-8f29-789f320fe840 --interactive"}},
		{Name: "task-respond", Short: "Submit reviewed Task input and return a status snapshot", Positionals: []string{"[<slug>]"}, Flags: taskRespondFlags, Examples: []string{"gregale mcp client respond --app my-mcp --token-env MCP_TOKEN --task-receipt ./task.json --reviewed-input-file ./reviewed-input.json", "gregale mcp client respond --app my-mcp --token-env MCP_TOKEN --task-id 786512e2-9e0d-44bd-8f29-789f320fe840 --reviewed-input-file ./reviewed-input.json"}},
		{Name: "task-cancel", Short: "Request cooperative cancellation of a previously returned task", Positionals: []string{"[<slug>]"}, Flags: taskCancelFlags, Examples: []string{"gregale mcp client cancel --app my-mcp --task-id 786512e2-9e0d-44bd-8f29-789f320fe840", "gregale mcp client cancel --app my-mcp --task-receipt ./task.json --token-env MCP_TOKEN"}},
		{Name: "tasks", Short: "Configure, release and inspect durable task workers", Subcommands: []cliSub{

			{Name: "bindings", Short: "Qualify or inspect hosted Task bindings", Positionals: []string{"<qualify|get|revoke>"}, Notes: []string{"Owner-selected native managed PostgreSQL references only. Qualification runs bounded read-only catalog probes once per source intent; evidence expires within one minute or on drift. Credentials remain private and execution requires separate owner authorization."}, Flags: []cliFlag{
				{Name: "id", Value: "INTENT", Short: "Retained source intent identity"},
				{Name: "intent-sha256", Value: "DIGEST", Short: "Exact approved intent digest"},
				{Name: "review-sha256", Value: "DIGEST", Short: "Exact approved review digest"},
				{Name: "namespace", Value: "NAMESPACE", Short: "Task queue namespace"},
				{Name: "web-database-ref", Value: "REF", Short: "Web native managed PostgreSQL reference"},
				{Name: "worker-database-ref", Value: "REF", Short: "Worker native managed PostgreSQL reference"},
				{Name: "migration-database-ref", Value: "REF", Short: "Worker migration-only reference"},
				{Name: "observer-database-ref", Value: "REF", Short: "Observer read-only reference"},
				{Name: "binding-sha256", Value: "DIGEST", Short: "Exact binding fingerprint for revocation"},
			}, Examples: []string{"gregale mcp server tasks bind get --id INTENT", "gregale mcp server tasks bind revoke --id INTENT --binding-sha256 DIGEST"}},
			{Name: "rehearsal", Short: "Plan or approve an isolated hosted Task rehearsal", Positionals: []string{"<plan|get|approve|revoke>"}, Notes: []string{"An unscoped personal administrator API key is required. A plan reserves a disposable target identity and expires with the passing binding evidence. Approval records one decision and creates no runtime resources."}, Flags: []cliFlag{
				{Name: "id", Value: "INTENT", Short: "Retained source intent identity", Req: true},
				{Name: "intent-sha256", Value: "DIGEST", Short: "Exact retained intent digest for plan"},
				{Name: "review-sha256", Value: "DIGEST", Short: "Exact approved review digest for plan"},
				{Name: "binding-sha256", Value: "DIGEST", Short: "Exact passing binding digest for plan"},
				{Name: "plan-sha256", Value: "DIGEST", Short: "Exact rehearsal plan digest for a decision"},
			}},
			{Name: "source-review", Short: "Inspect or decide on retained hosted Task source", Positionals: []string{"<get|check|approve|reject|revoke>"}, Notes: []string{"Source is retained for the original fifteen-minute deadline. Review metadata is readable by its requester and owner; decisions require an unscoped personal owner. Approval binds the exact source review and grants no credential or execution authority. Checks permanently invalidate observed drift."}, Flags: []cliFlag{
				{Name: "id", Short: "retained hosted source review identity", Value: "ID", Req: true},
				{Name: "review-sha256", Short: "exact review fingerprint for checks and decisions", Value: "SHA256"},
				{Name: "intent-sha256", Short: "exact intent digest for owner decisions", Value: "SHA256"},
			}, Examples: []string{"gregale mcp server tasks audit get --id INTENT", "gregale mcp server tasks audit approve --id INTENT --intent-sha256 DIGEST --review-sha256 REVIEW"}},
			{Name: "execution", Short: "Authorize, inspect or plan recovery for a guarded Task release", Positionals: []string{"<authorize|apply|get|guard|inspect|plan-recovery|retire-qualify|retire-approve|retire-revoke|retire>"}, Notes: []string{"Execution authority is separate from review approval. Only the requesting key can apply. Inspect and plan-recovery use native GET APIs and require no local files or bindings. Recovery plans include lifecycle progress and the next step, never grant execution, and never resume fenced executors or repeat committed recovery work. Retirement requires retained restore/quarantine results, separate owner qualification/approval and execution consent. Pending retirement only reconciles shutdown."}, Flags: []cliFlag{
				{Name: "id", Short: "exact reviewed intent identity", Value: "ID", Req: true},
				{Name: "operation-id", Short: "immutable owner-selected execution identity", Value: "ID"},
				{Name: "handover-id", Short: "settled recovery identity for retirement", Value: "ID"},
				{Name: "qualification-sha256", Short: "separate retirement qualification digest", Value: "SHA256"},
				{Name: "allow-local-checks", Short: "allow reviewed local checks for retire-qualify", Bool: true},
				{Name: "plan", Short: "owner-reviewed plan, authorize only", Value: "PATH"},
				{Name: "bindings-file", Short: "private owner binding JSON, authorize only", Value: "PATH"},
				{Name: "intent-sha256", Short: "owner-reviewed digest, authorize only", Value: "SHA256"},
				{Name: "allow-tool-execution", Short: "explicit consent to reviewed code, migrations and release effects", Bool: true},
			}},
			{Name: "intent", Short: "Prepare, inspect or decide on a durable Task stack review", Positionals: []string{"<prepare|get|approve|reject|revoke>"}, Notes: []string{"Records the owner decision on the pinned review. Approval covers the pinned review only and grants no execution authority. Prepare, get and approve re-review --plan; get invalidates observed drift. Reject/revoke use the retained review and need no source files."}, Flags: []cliFlag{
				{Name: "plan", Short: "local native plan required by prepare/get/approve", Value: "PATH"},
				{Name: "id", Short: "stable intent ID; generated on prepare if omitted", Value: "ID"},
				{Name: "reason", Short: "reviewable purpose required by prepare", Value: "TEXT"},
				{Name: "intent-sha256", Short: "exact digest required by owner decisions", Value: "SHA256"},
			}, Examples: []string{"gregale mcp server tasks review prepare --plan release.json --reason 'Review reports worker upgrade'", "gregale mcp server tasks review get --id INTENT --plan release.json", "gregale mcp server tasks review approve --id INTENT --plan release.json --intent-sha256 DIGEST"}},
			{Name: "configure", Short: "Preview or apply non-secret role settings before first deployment", Flags: []cliFlag{
				{Name: "app", Short: "reserved task app slug", Value: "SLUG", Req: true},
				{Name: "role", Short: "task process role", Value: "ROLE", Req: true, ClosedSet: []string{"web", "worker", "observer"}},
				{Name: "namespace", Short: "shared stable queue namespace", Value: "NAME", Req: true},
				{Name: "worker-app", Short: "metrics destination for worker or observer", Value: "SLUG"},
				{Name: "apply", Short: "write the previewed non-secret settings", Bool: true},
			}, Examples: []string{"gregale mcp server tasks configure --app reports-worker --role worker --namespace reports --worker-app reports-worker", "gregale mcp server tasks configure --app reports-observer --role observer --namespace reports --worker-app reports-worker --apply"}},
			{Name: "release", Short: "Review, deploy and resume a gated web and worker release", Positionals: []string{"[plan|run|status|recover|restore|quarantine|retire]"}, Notes: []string{"plan performs offline source review without --state; all other actions require --state. Review does not run migrations, execute Task code or certify deployed bindings."}, Flags: []cliFlag{
				{Name: "resume", Short: "resume a healthy failed rollout (recover only)"},
				{Name: "plan", Short: "native deployment plan JSON", Value: "PATH", Req: true},
				{Name: "state", Short: "persistent release journal outside source directories; required except for plan", Value: "PATH"},
			}, Examples: []string{"gregale mcp server tasks deploy plan --plan release.json --json", "gregale mcp server tasks deploy --plan release.json --state ./release-state.json", "gregale mcp server tasks deploy status --plan release.json --state ./release-state.json"}},
			{Name: "setup", Short: "Preview or apply the task-backlog scaling policy", Flags: []cliFlag{
				{Name: "app", Short: "worker app slug (defaults to the linked project app)", Value: "SLUG"},
				{Name: "min", Short: "minimum replicas (default 1; use 0 with an always-on observer)", Value: "N"},
				{Name: "max", Short: "maximum replicas (default 10)", Value: "N"},
				{Name: "target", Short: "outstanding tasks per worker (default 4)", Value: "N"},
				{Name: "observer-app", Short: "separate always-on observer publishing worker metrics", Value: "SLUG"},
				{Name: "apply", Short: "apply the proposed worker scaling policy", Bool: true},
			}, Examples: []string{"gregale mcp server tasks setup --app mcp-worker", "gregale mcp server tasks setup --app mcp-worker --observer-app mcp-observer --min 0 --apply"}},
			{Name: "observer", Short: "Validate observer credentials, namespace and metric readiness", Subcommands: []cliSub{
				{Name: "setup", Short: "Inspect the observer and optionally ensure minimum one replica", Flags: []cliFlag{
					{Name: "app", Short: "observer worker app slug", Value: "SLUG", Req: true},
					{Name: "worker-app", Short: "task worker app slug", Value: "SLUG", Req: true},
					{Name: "config", Short: "local MCP source config (default gregale-mcp.json)", Value: "PATH"},
					{Name: "apply", Short: "ensure at least one configured observer replica", Bool: true},
				}},
				{Name: "status", Short: "Read observer configuration and heartbeat freshness", Flags: []cliFlag{
					{Name: "app", Short: "observer slug (defaults to linked observer)", Value: "SLUG"},
					{Name: "worker-app", Short: "task worker app slug", Value: "SLUG", Req: true},
					{Name: "config", Short: "optional local MCP source config", Value: "PATH"},
				}},
			}},
			{Name: "status", Short: "Show task scaling policy and custom metric freshness", Flags: []cliFlag{
				{Name: "app", Short: "worker app slug (defaults to the linked project app)", Value: "SLUG"},
				{Name: "details", Short: "include observer handler-version compatibility details", Bool: true},
				{Name: "require-fresh", Short: "fail when required metrics or observer signals are unavailable", Bool: true},
				{Name: "max-oldest-age", Short: "maximum oldest queued Task age", Value: "DURATION"},
				{Name: "max-without-compatible-worker", Short: "maximum pending Tasks without compatible workers", Value: "N"},
				{Name: "sustain-for", Short: "require a violation to persist before failing", Value: "DURATION"},
				{Name: "poll-interval", Short: "poll interval for sustained checks (default 15s)", Value: "DURATION"},
			}, Examples: []string{"gregale mcp server tasks status --app mcp-worker --json"}},
		}},
		{Name: "watch", Short: "Watch caller-visible MCP catalog definitions for drift", Flags: []cliFlag{
			{Name: "url", Short: "full MCP endpoint URL", Value: "URL"},
			{Name: "app", Short: "resolve a Gregale app's public endpoint", Value: "SLUG"},
			{Name: "endpoint", Short: "endpoint path with --app (default /mcp)", Value: "PATH"},
			{Name: "token-env", Short: "environment variable containing an MCP client token", Value: "ENV"},
			{Name: "baseline", Short: "contract snapshot to watch for drift", Value: "PATH", Req: true},
			{Name: "interval", Short: "poll interval and stream reconciliation interval (default 30s)", Value: "DURATION"},
			{Name: "tools", Short: "subscribe to tool definition changes"},
			{Name: "resources", Short: "subscribe to resource and template definition changes"},
			{Name: "prompts", Short: "subscribe to prompt definition changes"},
		}, Examples: []string{"gregale mcp server watch --app my-mcp --baseline gregale-mcp.lock.json"}},
		{Name: "config", Short: "Emit remote MCP connection JSON without credentials", Positionals: []string{"[<slug>]"}, Flags: remote, Examples: []string{"gregale mcp server export --app my-mcp --name my-mcp"}},
		{Name: "lock", Short: "Capture MCP catalog definitions without invoking anything", Notes: []string{"Does not read resources, render prompts or invoke tools."}, Flags: []cliFlag{
			{Name: "url", Short: "full MCP endpoint URL", Value: "URL"},
			{Name: "app", Short: "resolve a Gregale app endpoint", Value: "SLUG"},
			{Name: "endpoint", Short: "endpoint path with --app (default /mcp)", Value: "PATH"},
			{Name: "token-env", Short: "environment variable containing a client token", Value: "ENV"},
			{Name: "legacy", Short: "use protocol 2025-11-25"},
			{Name: "out", Short: "snapshot destination (default gregale-mcp.lock.json)", Value: "PATH"},
			{Name: "force", Short: "replace an existing regular snapshot file"},
			{Name: "timeout", Short: "total discovery timeout (default 30s)", Value: "DURATION"},
		}, Examples: []string{"gregale mcp server lock --app my-mcp --out baseline.json"}},
		{Name: "diff", Short: "Compare local MCP catalogs and report changes needing review", Flags: []cliFlag{
			{Name: "before", Short: "baseline MCP contract snapshot", Value: "PATH", Req: true},
			{Name: "after", Short: "candidate MCP contract snapshot", Value: "PATH", Req: true},
			{Name: "check", Short: "fail on breaking changes or changes needing review"},
			{Name: "strict-catalog", Short: "require review when a caller gains visibility of any catalog definition"},
		}, Examples: []string{"gregale mcp server diff --before baseline.json --after candidate.json --check --json"}},
	}}
}

func mcpNotificationActionFlags() []cliFlag {
	return []cliFlag{{Name: "destination", Short: "receiver queue; omit for the whole event", Value: "primary|fallback"}, {Name: "app", Short: "owning app slug", Value: "SLUG", Req: true}, {Name: "event", Short: "head event", Value: "UUID", Req: true}, {Name: "expected-version", Short: "current head delivery version", Value: "N", Req: true}, {Name: "request-id", Short: "stable request ID; reuse on retries", Value: "UUID", Req: true}, {Name: "reason", Short: "operator reason", Value: "TEXT", Req: true}}
}

func mcpAttentionActionFlags() []cliFlag {
	return []cliFlag{{Name: "app", Short: "owning app slug", Value: "SLUG", Req: true}, {Name: "incident", Short: "incident", Value: "UUID", Req: true}, {Name: "expected-version", Short: "current attention version", Value: "N", Req: true}, {Name: "request-id", Short: "stable decision UUID; reuse on retries", Value: "UUID", Req: true}, {Name: "reason", Short: "operator reason", Value: "TEXT", Req: true}}
}

func mcpFallbackFlags(write bool) []cliFlag {
	flags := []cliFlag{{Name: "app", Short: "owning app slug", Value: "SLUG", Req: true}, {Name: "rule", Short: "readiness alert rule UUID", Value: "UUID", Req: true}}
	if write {
		flags = append(flags, cliFlag{Name: "expected-version", Short: "current fallback policy version", Value: "N", Req: true})
	}
	return flags
}

func mcpReminderDefaultsFlags(write bool) []cliFlag {
	flags := []cliFlag{{Name: "app", Short: "owning app slug", Value: "SLUG", Req: true}, {Name: "rule", Short: "readiness alert rule", Value: "UUID", Req: true}}
	if write {
		flags = append(flags, cliFlag{Name: "expected-version", Short: "current reminder defaults version", Value: "N", Req: true})
	}
	return flags
}
