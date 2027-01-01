package main

// sandboxBrowserRunMetaFlags are the flags that sandbox browser run, batches
// create and schedules set share (addSandboxBrowserRunFlags), then extra.
func sandboxBrowserRunMetaFlags(extra ...cliFlag) []cliFlag {
	return append([]cliFlag{
		{Name: "goal", Short: "what the run is to get done on the site, in words", Value: "TEXT"},
		{Name: "integration", Short: "the Anthropic or OpenAI AI gateway integration to call the model through (gregale ai integration list)", Value: "ID"},
		{Name: "model", Short: "the model (such as claude-sonnet-5-5)", Value: "MODEL"},
		{Name: "view", Short: "what the model works from: text (default) or screenshots, for a model that takes the computer toolset", Value: "VIEW", ClosedSet: []string{"text", "screenshots"}},
		{Name: "confirm", Short: "ask (default) has a person confirm steps that are hard to undo; never lets the goal decide", Value: "RULE", ClosedSet: []string{"ask", "never"}},
		{Name: "schema", Short: "the answer's JSON Schema: inline JSON, @FILE, or - for stdin (default: a text answer)", Value: "JSON"},
		{Name: "max-steps", Short: "the model turns the run may take, 1-100 (default 40)", Value: "N"},
		{Name: "profile", Short: "start signed in from this saved browser profile", Value: "NAME"},
		{Name: "profile-mode", Short: "read_write (default) or read_only", Value: "MODE", ClosedSet: []string{"read_write", "read_only"}},
		{Name: "type-credential", Short: "a login the run may type and never sees, from a secret group (repeatable)", Value: "NAME=GROUP/KEY@SITES[:totp]"},
		{Name: "device", Short: "the browser's device preset (gregale sandbox browser devices list)", Value: "NAME"},
		{Name: "record", Short: "record the session", Bool: true},
		{Name: "lifetime", Short: "end the run and its session after this long (default: the plan's longest)", Value: "DURATION"},
		{Name: "label", Short: "label K=V (repeatable)", Value: "K=V"},
		{Name: "recipe", Short: "repeat this saved recipe, which has its own page and goal (gregale sandbox browser recipes list)", Value: "NAME"},
		{Name: "skip-answer", Short: "end after the recipe's last step, with no answer and no model call", Bool: true},
		{Name: "signed-requests", Short: "sign the browser's requests as Gregale's, for sites that let known agents in (paid plans)", Bool: true},
	}, extra...)
}
