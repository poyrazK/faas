package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// authLinkCustomersFlag turns --link-customers into the app's settings
// (ADR-20261209093623): organization events need lifecycle events, so on
// turns those on too, and lifecycle events off turns organization events off.
func authLinkCustomersFlag(given map[string]bool, value string, set map[string]string) error {
	if given["link-customers"] {
		on, err := parseOnOff("link-customers", value)
		if err != nil {
			return err
		}
		if on && set["AUTH_LIFECYCLE_EVENTS"] == "0" {
			return errors.New("--link-customers on needs lifecycle events; drop --events off")
		}
		set["AUTH_ORG_EVENTS"] = authFlag(on)
		if on {
			set["AUTH_LIFECYCLE_EVENTS"] = "1"
		}
	}
	if set["AUTH_LIFECYCLE_EVENTS"] == "0" {
		set["AUTH_ORG_EVENTS"] = "0"
	}
	return nil
}

// authOrgClaim is the claim Gregale Auth tokens carry the active
// organization's ID in (with --org-claims on).
const authOrgClaim = "org_id"

// applyEdgeRuleCustomers expands `edge-rules create --customers auth-orgs`
// (ADR-20261209093623): the Auth organization's tenant from org_id, and
// tokens with no linked organization pass unattributed.
func applyEdgeRuleCustomers(mode, jwtAuth string, claim, unresolved *string) error {
	switch mode {
	case "":
		return nil
	case "auth-orgs":
	default:
		return fmt.Errorf("--customers takes auth-orgs, not %q", mode)
	}
	if jwtAuth == "" || *claim != "" || *unresolved != "" {
		return errors.New("--customers auth-orgs needs --jwt-auth and replaces --jwt-platform-tenant-external-ref-claim and --jwt-platform-tenant-unresolved")
	}
	*claim, *unresolved = authOrgClaim, api.EdgeRuleTenantUnresolvedPass
	return nil
}

func setAuthCustomerLink(ctx context.Context, client *api.Client, slug string, on bool) error {
	out, err := client.SetAuthCustomers(ctx, slug, on)
	if err != nil {
		return err
	}
	if !jsonOutput {
		if on {
			PrintOK(osStdout, "%s's organizations become platform tenants keyed by organization ID; existing ones follow after the restart", out.App)
		} else {
			PrintOK(osStdout, "%s's organizations no longer change platform tenants; the tenants stay", out.App)
		}
	}
	return nil
}

// authCustomersSummary is the customers line of `gregale auth status`, and
// the organizations that could not become tenants.
func authCustomersSummary(c api.AuthCustomersResponse) (string, []string) {
	if !c.Linked {
		return "not linked (gregale auth config " + c.App + " --link-customers on)", nil
	}
	statuses := make([]string, 0, len(c.Counts))
	for status := range c.Counts {
		statuses = append(statuses, status)
	}
	sort.Strings(statuses)
	parts := []string{}
	for _, status := range statuses {
		parts = append(parts, fmt.Sprintf("%d %s", c.Counts[status], strings.ReplaceAll(status, "_", " ")))
	}
	line := "linked"
	if len(parts) > 0 {
		line += "; " + strings.Join(parts, ", ")
	}
	var warnings []string
	for _, org := range c.Orgs {
		switch org.Status {
		case "conflict":
			warnings = append(warnings, fmt.Sprintf("organization %s is not a tenant: another linked Auth app's organization already follows the tenant with external reference %s", org.Slug, org.OrgID))
		case "over_limit":
			warnings = append(warnings, fmt.Sprintf("organization %s is not a tenant: the account is at its platform tenant limit; free room, then run --link-customers off and on again", org.Slug))
		}
	}
	return line, warnings
}
