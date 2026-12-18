package issues

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

func normalizeContext(in *api.IssueEvent, sanitize func(string, int) string) error {
	if in.BreadcrumbsDropped < 0 {
		in.BreadcrumbsDropped = 0
	}
	dropped := func(n int) {
		in.BreadcrumbsDropped = min(in.BreadcrumbsDropped+n, api.IssueFrameCoordinateMax)
	}
	// Context is supporting evidence: anything outside its bounds is
	// trimmed and counted, never a reason to lose the failure itself
	// (Issues hunt r141). SDKs append breadcrumbs oldest first, so the
	// most recent ones are kept.
	crumbs := in.Breadcrumbs
	if len(crumbs) > api.IssueBreadcrumbsMax {
		dropped(len(crumbs) - api.IssueBreadcrumbsMax)
		crumbs = crumbs[len(crumbs)-api.IssueBreadcrumbsMax:]
	}
	breadcrumbs := make([]api.IssueBreadcrumb, 0, len(crumbs))
	for _, entry := range crumbs {
		entry.Category = breadcrumbCategory(entry.Category)
		entry.Level = breadcrumbLevel(entry.Level)
		if entry.OccurredAt.IsZero() || entry.OccurredAt.After(in.OccurredAt.Add(api.IssueMaxClockSkew)) || entry.OccurredAt.Before(in.OccurredAt.Add(-api.IssueBreadcrumbMaxAge)) {
			dropped(1)
			continue
		}
		entry.Message = boundedContextText(strings.ToValidUTF8(strings.ReplaceAll(entry.Message, "\x00", ""), "\uFFFD"), api.IssueBreadcrumbMessageMaxBytes, sanitize)
		breadcrumbs = append(breadcrumbs, entry)
	}
	in.Breadcrumbs = breadcrumbs
	keys := make([]string, 0, len(in.Tags))
	for key := range in.Tags {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	tags := make(map[string]string, min(len(in.Tags), api.IssueTagsMax))
	for _, key := range keys {
		value := in.Tags[key]
		if !api.IsIssueTagKeyAllowed(key) {
			in.Redactions = append(in.Redactions, "issue_tag_allowlist")
			continue
		}
		if len(tags) == api.IssueTagsMax || !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
			in.Redactions = append(in.Redactions, "issue_tag_limit")
			continue
		}
		tags[key] = boundedContextText(value, api.IssueTagValueMaxBytes, sanitize)
	}
	in.Tags = tags
	return nil
}

// breadcrumbCategory maps a reporter's category onto the stored
// vocabulary; anything unknown is kept as "custom".
func breadcrumbCategory(category string) string {
	switch c := strings.ToLower(strings.TrimSpace(category)); c {
	case "http", "db", "cache", "workflow", "log", "custom":
		return c
	case "fetch", "xhr", "request", "net", "network":
		return "http"
	case "sql", "query", "database":
		return "db"
	case "console", "logger", "logging":
		return "log"
	default:
		return "custom"
	}
}

// breadcrumbLevel accepts the level names common logging libraries use.
func breadcrumbLevel(level string) string {
	switch l := strings.ToLower(strings.TrimSpace(level)); l {
	case "debug", "info", "warning", "error":
		return l
	case "trace", "verbose":
		return "debug"
	case "warn":
		return "warning"
	case "err", "fatal", "critical", "crit", "panic", "emergency", "alert":
		return "error"
	default:
		return "info"
	}
}

// The legacy sanitizer can append an ellipsis beyond its truncation budget.
// Context has strict byte caps independent of that legacy grouping behavior.
func boundedContextText(value string, limit int, sanitize func(string, int) string) string {
	value = sanitize(value, limit)
	if len(value) <= limit {
		return value
	}
	end := limit
	for end > 0 && !utf8.ValidString(value[:end]) {
		end--
	}
	return value[:end]
}
