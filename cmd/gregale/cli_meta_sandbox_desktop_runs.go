package main

// sandboxDesktopRunMetaFlags are the flags that sandbox desktop run, batches
// create and schedules set share (addSandboxDesktopRunFlags), then extra.
func sandboxDesktopRunMetaFlags(extra ...cliFlag) []cliFlag {
	return append([]cliFlag{
		{Name: "goal", Short: "what the run is to get done on the desktop, in words", Value: "TEXT"},
		{Name: "integration", Short: "the Anthropic or OpenAI AI gateway integration to call the model through (gregale ai integration list)", Value: "ID"},
		{Name: "model", Short: "the model, one that takes the computer toolset (such as claude-sonnet-5-5)", Value: "MODEL"},
		{Name: "schema", Short: "the answer's JSON Schema: inline JSON, @FILE, or - for stdin (default: a text answer)", Value: "JSON"},
		{Name: "max-steps", Short: "the model turns the run may take, 1-100 (default 40)", Value: "N"},
		{Name: "resolution", Short: "the new desktop's screen (default 1024x768)", Value: "WxH"},
		{Name: "profile", Short: "start the new desktop from this saved desktop profile", Value: "NAME"},
		{Name: "profile-mode", Short: "read_write (default) or read_only", Value: "MODE"},
		{Name: "network", Short: "the new desktop's network: web (default) or none", Value: "MODE"},
		{Name: "type-credential", Short: "a login the run may type and never sees, from a secret group (repeatable)", Value: "NAME=GROUP/KEY@SITES[:totp]"},
		{Name: "record", Short: "record the new desktop", Bool: true},
		{Name: "lifetime", Short: "end the run and its desktop after this long (default: the plan's longest)", Value: "DURATION"},
		{Name: "label", Short: "label for the new desktop (repeatable)", Value: "K=V"},
		{Name: "file", Short: "a file or directory to put in the new desktop's /workspace (repeatable)", Value: "PATH"},
	}, extra...)
}
