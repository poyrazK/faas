package main

// insightsMetaCommon is the flags every `gregale insights` query takes.
func insightsMetaCommon() []cliFlag {
	return []cliFlag{
		{Name: "project", Short: "project slug (default: the linked checkout's)", Value: "slug"},
		{Name: "environment", Short: "named environment (default production)", Value: "slug"},
		{Name: "from", Short: "RFC 3339 time or duration ago such as 14d (default 7 days, 28 for retention)", Value: "TIME"},
		{Name: "until", Short: "RFC 3339 time or duration ago (default now)", Value: "TIME"},
		{Name: "unit", Short: "customer (default) or subject", Value: "UNIT"},
		{Name: "by", Short: "breakdown: flag:KEY, property:KEY or profile:KEY", Value: "BREAKDOWN"},
	}
}

// insightCohortMetaScope is the project scope of `insight cohort` commands.
func insightCohortMetaScope() []cliFlag {
	return []cliFlag{
		{Name: "project", Short: "project slug (default: the linked checkout's)", Value: "slug"},
		{Name: "environment", Short: "named environment (default production)", Value: "slug"},
	}
}

func insightImportMeta() cliSub {
	return cliSub{Name: "imports", Short: "Import past events from PostHog, Mixpanel or a file", Notes: []string{
		"Imported events count in series, funnels, retention and paths. They never reach experiments, cohorts or export destinations.",
		"Imports have a monthly allowance of their own, as large as the plan's event quota, and go back as far as the plan keeps events, at most 90 days."}, Subcommands: []cliSub{
		{Name: "create", Short: "Import the events of one or more files", Positionals: []string{"<file>", "[<file>...]"}, Notes: []string{
			"Reads PostHog batch exports (JSON lines), Mixpanel raw exports, and JSON lines or CSV with an event, a timestamp and a user. Files may be gzipped. Several files make one import.",
			"An import that stopped goes on when you run the same command again, and the same files are never imported twice.",
			"Names become snake case: Sign Up is imported as sign_up, and a page view as page_viewed. The tool's own events ($identify and the like) are left out."},
			Examples: []string{
				"gregale insight import create events.jsonl.gz --until 2026-12-20T00:00:00Z --dry-run",
				"gregale insight import create export/*.jsonl --event 'Sign Up' --event '$pageview' --property plan",
				"gregale insight import create events.csv --map 'Order Completed=order' --value-property cents"},
			Flags: append(insightCohortMetaScope(),
				cliFlag{Name: "dry-run", Short: "show what would be imported and stop", Bool: true},
				cliFlag{Name: "format", Short: "posthog, mixpanel, gregale or csv (default: detected)", Value: "FORMAT"},
				cliFlag{Name: "from", Short: "import events from this RFC 3339 time or duration ago such as 30d (default: as far as the plan keeps events)", Value: "TIME"},
				cliFlag{Name: "until", Short: "import events before this time; set it to when live events started (default now)", Value: "TIME"},
				cliFlag{Name: "event", Short: "import only this event, by its name in the file (repeatable)", Value: "NAME", Repeatable: true},
				cliFlag{Name: "map", Short: "import an event under another name (repeatable)", Value: "SOURCE=NAME", Repeatable: true},
				cliFlag{Name: "property", Short: "keep this property (repeatable; path, referrer and utm_ properties of PostHog and Mixpanel are always kept)", Value: "SOURCE[=KEY]", Repeatable: true},
				cliFlag{Name: "customer-property", Short: "property that holds the customer's external reference", Value: "KEY"},
				cliFlag{Name: "value-property", Short: "property whose whole number becomes the event's value", Value: "KEY"},
				cliFlag{Name: "time-zone", Short: "time zone of times that do not name one (default UTC); Mixpanel projects created before 2023 export their project's", Value: "ZONE"})},
		{Name: "list", Short: "List the environment's imports and what is left of the allowance", Flags: insightCohortMetaScope()},
		{Name: "delete", Short: "Undo an import: delete all its events", Positionals: []string{"<id>"}, Flags: insightCohortMetaScope()},
	}}
}
