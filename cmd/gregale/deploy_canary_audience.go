package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/api/canary"
)

// canaryAudienceFlags are the deploy flags of a customer stage
// (ADR-20261224150000).
type canaryAudienceFlags struct {
	who      string
	duration string
}

func (f canaryAudienceFlags) set() bool { return strings.TrimSpace(f.who) != "" }

// apply checks the flags against the rest of the rollout and chooses the
// ladder after the customer stage. It runs before --safe is expanded: a safe
// rollout normally waits for 100%, which a stage of an hour or more would
// turn into a hung command, so an audience keeps safe's ladder and rollback
// but not its wait.
func (f canaryAudienceFlags) apply(explicit map[string]bool, noTraffic bool, safe *bool, canaryPreset *string) error {
	if !f.set() {
		if explicit["canary-audience"] {
			return errors.New("--canary-audience needs customer:ID, customer:ref:REF, plan:NAME or cohort:KEY")
		}
		if explicit["canary-audience-for"] {
			return errors.New("--canary-audience-for requires --canary-audience")
		}
		return nil
	}
	if noTraffic || explicit["traffic-percent"] {
		return errors.New("--canary-audience cannot be combined with --no-traffic or --traffic-percent")
	}
	if *canaryPreset == "none" {
		return errors.New("--canary-audience needs a canary after it; use --rollout safe or fast, or leave --rollout out")
	}
	if *safe {
		if explicit["canary-preset"] || explicit["canary-stages"] {
			return fmt.Errorf("%s cannot be combined with --canary-preset or --canary-stages", safeFlagName(explicit))
		}
		*safe = false
	}
	if *canaryPreset == "" && !explicit["canary-stages"] {
		*canaryPreset = api.DefaultReleaseCanaryPreset
	}
	return nil
}

// addTo parses the flags onto a canary built from the preset.
func (f canaryAudienceFlags) addTo(spec *api.CanaryPresetSpec) error {
	if !f.set() || spec == nil {
		return nil
	}
	audience, err := parseCanaryAudience(f.who)
	if err != nil {
		return fmt.Errorf("--canary-audience: %w", err)
	}
	if f.duration != "" {
		d, err := time.ParseDuration(f.duration)
		if err != nil || d < api.CanaryAudienceMinDuration || d > api.CanaryAudienceMaxDuration {
			return fmt.Errorf("--canary-audience-for=%q must be a duration from %s to %s, such as 1h",
				f.duration, shortDuration(api.CanaryAudienceMinDuration), shortDuration(api.CanaryAudienceMaxDuration))
		}
	}
	spec.Audience = &canary.AudienceRequest{Audience: audience, Duration: f.duration}
	return nil
}

// describe prefixes the preflight's release line with the customer stage.
func (f canaryAudienceFlags) describe(release string) string {
	if !f.set() {
		return release
	}
	duration := f.duration
	if duration == "" {
		duration = shortDuration(api.CanaryAudienceDefaultDuration)
	}
	return fmt.Sprintf("chosen customers first (%s) for at least %s, then %s", f.who, duration, release)
}

// parseCanaryAudience reads "customer:ref:acme,plan:pro,cohort:beta".
func parseCanaryAudience(raw string) (canary.Audience, error) {
	var out canary.Audience
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		kind, value, ok := strings.Cut(item, ":")
		value = strings.TrimSpace(value)
		if !ok || value == "" || value == "ref:" {
			return out, fmt.Errorf("%q must be customer:ID, customer:ref:REF, plan:NAME or cohort:KEY", item)
		}
		switch kind {
		case "customer":
			out.Customers = append(out.Customers, value)
		case "plan":
			out.Plans = append(out.Plans, value)
		case "cohort":
			out.Cohorts = append(out.Cohorts, value)
		default:
			return out, fmt.Errorf("%q must be customer:ID, customer:ref:REF, plan:NAME or cohort:KEY", item)
		}
	}
	return out, nil
}

// inCanaryAudienceStage reports whether only the chosen customers get this
// release now.
func inCanaryAudienceStage(d api.DeploymentResponse) bool {
	return d.CanaryAudience != nil && d.CanaryStep == 0 && d.CanaryTotalSteps > 0 &&
		(d.RolloutState == "pending" || d.RolloutState == "rolling_out")
}

// rolloutPosition is where a rollout stands, "10% traffic" or the customer
// stage, whose 0% share would read as nobody being served.
func rolloutPosition(d api.DeploymentResponse) string {
	if inCanaryAudienceStage(d) {
		return "the customer stage"
	}
	return fmt.Sprintf("%d%% traffic", d.TrafficPercent)
}

// describeRolloutHold explains a hold. A customer stage counts only the
// chosen customers' requests, never the current release's.
func describeRolloutHold(d api.DeploymentResponse) string {
	hold := d.RolloutHold
	if inCanaryAudienceStage(d) && hold != nil && hold.Rule == api.RolloutRuleHoldInsufficient && hold.Candidate != nil {
		return fmt.Sprintf("%d of %d requests from the chosen customers so far", hold.Candidate.Requests, api.CanaryAudienceMinRequests)
	}
	return describeRolloutDecision(hold)
}
