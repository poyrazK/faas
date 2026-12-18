package mcpmanagement

import (
	"fmt"
	"maps"
	"regexp"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// RouteInvestigationLead identifies the first retained request to inspect.
type RouteInvestigationLead struct {
	Code          string                  `json:"code"`
	Label         string                  `json:"label"`
	Summary       string                  `json:"summary"`
	Signal        *RouteFailurePattern    `json:"signal,omitempty"`
	SampleCount   int                     `json:"sample_count"`
	ExaminedCount int                     `json:"examined_count"`
	Incomplete    bool                    `json:"incomplete"`
	Mixed         bool                    `json:"mixed"`
	Inspect       *Recovery               `json:"inspect,omitempty"`
	DriverChange  *api.ReleaseDiffPackage `json:"driver_change,omitempty"`
	Compare       *Recovery               `json:"compare,omitempty"`
}

func routeInvestigationLead(sample routeFailureSample, pair *RouteRequestComparison, diff *RouteReleaseDiff, change *api.ReleaseDiffPackage, fallback *Recovery) *RouteInvestigationLead {
	patterns := sample.patterns
	lead := &RouteInvestigationLead{
		SampleCount: patterns.SampleCount, ExaminedCount: patterns.ExaminedCount, Incomplete: patterns.Incomplete,
		Mixed: len(patterns.Patterns) > 1, Inspect: sample.representative,
	}
	if lead.Inspect == nil {
		lead.Inspect = fallback
	}
	if signal := sample.strongestPostgres(); signal != nil && signal.Representative != nil && change != nil && diff != nil && diff.Compare != nil {
		compare := *diff.Compare
		compare.Arguments = maps.Clone(compare.Arguments)
		compare.Arguments["package_name"] = change.Name
		lead.Code, lead.Label = "postgresql_driver_change", "PostgreSQL"
		lead.Signal, lead.Inspect = signal, signal.Representative
		lead.DriverChange, lead.Compare = change, &compare
		lead.Summary = fmt.Sprintf("%d of %d sampled failures recorded a %s.", signal.RequestCount, lead.SampleCount, signal.Label)
	} else if signal := dominantRouteFailurePattern(patterns); signal != nil {
		lead.Code, lead.Label = signal.Code, signal.Label
		lead.Signal, lead.Inspect = signal, signal.Representative
		lead.Summary = fmt.Sprintf("%d of %d sampled failures recorded this signal.", signal.RequestCount, lead.SampleCount)
	} else if lead.Mixed {
		lead.Code, lead.Label = "mixed_signals", "Mixed signals"
		lead.Summary = "The sampled failures recorded multiple signals without a clear lead."
	} else {
		lead.Code, lead.Label = "limited_evidence", "Limited evidence"
		lead.Summary = "There was too little retained evidence to prioritize a failure signal."
	}
	if lead.Signal != nil {
		contrast, _ := pairedRouteSignalSummary(*lead.Signal, pair)
		lead.Summary += contrast
		if lead.Mixed {
			lead.Summary += " Other signals were also recorded."
		}
	}
	if lead.Incomplete {
		lead.Summary += fmt.Sprintf(" Sample evidence was incomplete (%d of %d selected failures examined).", lead.ExaminedCount, lead.SampleCount)
	}
	if lead.Inspect == nil {
		lead.Summary += " A verified request to inspect was unavailable."
	}
	return lead
}

// The sampler sorts patterns by count. A repeated signal must have a unique
// majority of selected failures, including any that could not be classified.
func dominantRouteFailurePattern(patterns *RouteFailurePatterns) *RouteFailurePattern {
	if patterns.SampleCount < 3 || len(patterns.Patterns) == 0 {
		return nil
	}
	first := &patterns.Patterns[0]
	if first.Representative == nil || first.RequestCount <= patterns.SampleCount/2 ||
		len(patterns.Patterns) > 1 && first.RequestCount == patterns.Patterns[1].RequestCount {
		return nil
	}
	return first
}

// A signal shared with a matched 2xx is counterevidence. Check every matching
// dependency group before claiming that the successful request avoided it.
func pairedRouteSignalSummary(signal RouteFailurePattern, pair *RouteRequestComparison) (summary string, shared bool) {
	if pair == nil || (pair.Status != "available" && pair.Status != "partial") ||
		pair.Failed == nil || pair.Successful == nil || pair.Failed.Inspect == nil ||
		signal.Representative == nil || pair.Failed.HTTPStatus/100 != 5 || pair.Successful.HTTPStatus/100 != 2 {
		return "", false
	}
	id, _ := signal.Representative.Arguments["request_id"].(string)
	if id == "" || id != pair.Failed.Inspect.Arguments["request_id"] {
		return "", false
	}
	// Guest outcomes are observed independently of dependency spans.
	switch signal.Code {
	case "guest_timeout", "guest_handler_error", "guest_canceled":
		outcome := strings.TrimPrefix(signal.Code, "guest_")
		if pair.Failed.GuestOutcome == outcome && pair.Successful.GuestOutcome == outcome {
			return " The paired successful request recorded the same guest outcome.", true
		}
		if pair.Failed.GuestOutcome == outcome && pair.Successful.GuestOutcome == "ok" {
			return " The paired successful request completed guest execution.", false
		}
	case "startup_failure":
		if pair.Failed.ColdBoot && pair.Successful.ColdBoot && pair.Successful.GuestOutcome == "ok" {
			return " The paired cold-boot request completed guest execution.", false
		}
	default:
		// Missing spans can hide a shared failure. Retain observed counterevidence
		// even when the pair is too incomplete to establish a positive contrast.
		complete := pair.Status == "available" && !pair.Truncated
		for _, dep := range pair.Dependencies {
			if dep.Failed == nil || dep.Successful == nil {
				continue
			}
			category := "dependency"
			if isDatabaseDependencyKind(dep.Kind) {
				category = "database"
			}
			if strings.HasPrefix(signal.Code, "postgresql_") && (dep.Kind == "postgresql" || dep.Kind == "managed_postgres") {
				category = "postgresql"
			}
			if signal.Code != category+"_"+dep.Failed.Outcome {
				continue
			}
			if dep.Successful.Outcome == dep.Failed.Outcome {
				return fmt.Sprintf(" The paired successful request recorded the same %s dependency failure.", dep.Label), true
			}
			if complete && dep.Successful.Outcome == "ok" && summary == "" {
				summary = fmt.Sprintf(" The paired successful request completed calls in the same %s dependency group.", dep.Label)
			}
		}
	}
	return summary, false
}

var recordedPackageVersion = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+!,-]*$`)

func (m *management) postgresDriverChange(changes []api.ReleaseDiffPackage) *api.ReleaseDiffPackage {
	versionKnown := func(v string) bool {
		return len(v) <= releaseDiffDetailsMaxFieldBytes && recordedPackageVersion.MatchString(v) && m.clean(v) == v
	}
	for _, change := range changes {
		switch change.Name {
		case "pkg:npm/pg", "pkg:pypi/psycopg", "pkg:pypi/psycopg2", "pkg:pypi/psycopg2-binary", "pkg:pypi/asyncpg",
			"pkg:golang/github.com/jackc/pgx/v5", "pkg:golang/github.com/lib/pq":
			if change.From != change.To && versionKnown(change.From) && versionKnown(change.To) {
				return &change
			}
		}
	}
	return nil
}
