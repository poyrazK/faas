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

// insightAccountsMetaCommon is the flags of the commands that read customers
// rather than a unit of choice.
func insightAccountsMetaCommon() []cliFlag {
	return append(insightCohortMetaScope(),
		cliFlag{Name: "from", Short: "RFC 3339 time or duration ago such as 36h (default 7 days)", Value: "TIME"},
		cliFlag{Name: "until", Short: "RFC 3339 time or duration ago (default now)", Value: "TIME"},
		cliFlag{Name: "after", Short: "the cursor a longer list ended with", Value: "CURSOR"})
}

// insightDropOffMetaCommon is insightAccountsMetaCommon with the longer
// default range of `insight funnel explain`.
func insightDropOffMetaCommon() []cliFlag {
	out := insightAccountsMetaCommon()
	for i := range out {
		if out[i].Name == "from" {
			out[i].Short = "RFC 3339 time or duration ago such as 14d (default: 7 days and the window)"
		}
	}
	return out
}
