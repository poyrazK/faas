package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// buildConsumerSignupRequest validates the sign-up verbs of `gregale
// consumers` (ADR-20261021143000); handled is false for every other verb.
func buildConsumerSignupRequest(verb string, f consumerFlags) (any, bool, error) {
	if verb != "signup-set" {
		return nil, false, nil
	}
	if strings.TrimSpace(f.displayName) == "" {
		return nil, true, errors.New("--display-name is required")
	}
	if f.trialDays < 0 || f.dailyLimit < 0 {
		return nil, true, errors.New("--trial-days and --daily-limit cannot be negative")
	}
	enabled := !f.disabled
	req := api.PutConsumerSignupRequest{Enabled: &enabled, DisplayName: strings.TrimSpace(f.displayName), TermsURL: f.termsURL,
		ReturnURL: f.returnURL, TrialDays: f.trialDays, DailyLimit: f.dailyLimit, CustomerPlanChanges: f.customerPlanChanges,
		CustomerClosing: f.customerClosing, OAuthConsumers: f.oauthConsumers, AccountTools: f.accountTools}
	if f.oauthConsumers && strings.TrimSpace(f.freePlan) == "" {
		return nil, true, errors.New("--oauth-consumers needs --free-plan: OAuth callers join the free plan")
	}
	if f.accountTools && !f.oauthConsumers {
		return nil, true, errors.New("--account-tools needs --oauth-consumers: the tools answer people signed in through the MCP server")
	}
	if f.keyScopes != "" {
		req.KeyScopes = splitList(f.keyScopes)
	}
	return req, true, nil
}

// splitList returns the trimmed, non-empty entries of a comma-separated
// list, keeping their case.
func splitList(text string) []string {
	var out []string
	for _, part := range strings.Split(text, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// callConsumerSignup calls the sign-up endpoints; handled is false for
// every other verb.
func callConsumerSignup(ctx context.Context, client *Client, verb string, args []string, f consumerFlags, request any) (any, bool, error) {
	slug := args[0]
	switch verb {
	case "signup":
		out, err := client.GetConsumerSignup(ctx, slug)
		return out, true, err
	case "signup-set":
		req := request.(api.PutConsumerSignupRequest)
		for _, name := range splitList(f.plans) {
			id, err := resolvePlanID(ctx, client, slug, name)
			if err != nil {
				return nil, true, err
			}
			req.PlanIDs = append(req.PlanIDs, id)
		}
		if name := strings.TrimSpace(f.freePlan); name != "" {
			id, err := resolvePlanID(ctx, client, slug, name)
			if err != nil {
				return nil, true, err
			}
			// The free plan is always offered.
			if !slices.Contains(req.PlanIDs, id) {
				req.PlanIDs = append(req.PlanIDs, id)
			}
			req.FreePlanID = id
		}
		out, err := client.PutConsumerSignup(ctx, slug, req)
		if err == nil {
			for _, note := range signupUnpaidNotes(ctx, client, out) {
				_, _ = fmt.Fprintln(osStderr, "Note: "+note)
			}
		}
		return out, true, err
	case "signup-delete":
		err := client.DeleteConsumerSignup(ctx, slug)
		if err != nil {
			return nil, true, err
		}
		return map[string]string{"status": "sign-up turned off"}, true, nil
	case "signups":
		out, err := client.ListConsumerSignups(ctx, slug)
		return out, true, err
	case "identities":
		out, err := client.ListConsumerIdentities(ctx, slug)
		return out, true, err
	case "identity-delete":
		if err := client.DeleteConsumerIdentity(ctx, slug, args[1]); err != nil {
			return nil, true, err
		}
		return map[string]string{"status": "unlinked; the next sign-in enrolls again or links by key"}, true, nil
	}
	return nil, false, nil
}

// signupUnpaidNotes says why an app that now takes paying customers would
// never charge them: its Stripe invoices stay drafts, or nothing bills the
// month. The settings are saved either way, so a failed read stays quiet.
func signupUnpaidNotes(ctx context.Context, client *Client, set api.ConsumerSignupSettingsResponse) []string {
	onlyFree := set.FreePlanID != "" && len(set.PlanIDs) == 1 && set.PlanIDs[0] == set.FreePlanID
	if !set.Enabled || onlyFree {
		return nil
	}
	var notes []string
	if conn, err := client.GetBillingConnection(ctx, "stripe"); err == nil && conn.Collection == "none" {
		notes = append(notes, "exported invoices stay drafts in Stripe, so saved cards are not charged. To charge them, reconnect with:"+
			"\n  gregale account billing-connection connect stripe --collection charge < stripe-key.txt")
	}
	schedule, err := client.GetBillingRunSchedule(ctx)
	var apiErr *APIError
	missing := errors.As(err, &apiErr) && apiErr.Problem.Status == http.StatusNotFound
	if missing || (err == nil && schedule.Export != "stripe") {
		notes = append(notes, "no monthly schedule sends invoices to Stripe. To bill every month automatically, run:"+
			"\n  gregale account billing-run schedule set --export stripe")
	}
	return notes
}

func printConsumerSignupResult(tw *tabwriter.Writer, out any) bool {
	switch v := out.(type) {
	case api.ConsumerSignupSettingsResponse:
		state := "open"
		if !v.Enabled {
			state = "closed: the page says this API does not take sign-ups"
		}
		plans := "default plan"
		if len(v.PlanIDs) > 0 {
			plans = strings.Join(v.PlanIDs, ", ")
		}
		_, _ = fmt.Fprintf(tw, "Sign-up\t%s\nPage\t%s\nName\t%s\nPlans\t%s\nKey scopes\t%s\nDaily limit\t%d\n", state, v.PageURL,
			v.DisplayName, plans, strings.Join(v.KeyScopes, ","), v.DailyLimit)
		if v.TrialDays > 0 {
			_, _ = fmt.Fprintf(tw, "Trial\t%d days\n", v.TrialDays)
		}
		if v.TermsURL != "" {
			_, _ = fmt.Fprintf(tw, "Terms\t%s\n", v.TermsURL)
		}
		if v.ReturnURL != "" {
			_, _ = fmt.Fprintf(tw, "Return\t%s\n", v.ReturnURL)
		}
		_, _ = fmt.Fprintf(tw, "Customers may\t%s\n", customerSelfService(v))
	case api.ConsumerSignupListResponse:
		_, _ = fmt.Fprintln(tw, "ID\tSTATUS\tEMAIL\tNAME\tCONSUMER\tCREATED")
		for _, s := range v.Signups {
			status := s.Status
			if !s.Livemode {
				status += " (test)"
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", s.ID, status, s.Email, s.Name, dashIfEmpty(s.ConsumerID),
				s.CreatedAt.Format(time.RFC3339))
		}
	case api.ConsumerIdentityListResponse:
		_, _ = fmt.Fprintln(tw, "ID\tCONSUMER\tISSUER\tSUBJECT\tEMAIL\tLINKED")
		for _, id := range v.Identities {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", id.ID, id.ConsumerID, id.Issuer, id.Subject, dashIfEmpty(id.Email),
				id.UpdatedAt.Format(time.RFC3339))
		}
	default:
		return false
	}
	return true
}

// customerSelfService names what customers may do with their own key
// (ADR-20261021183000).
func customerSelfService(v api.ConsumerSignupSettingsResponse) string {
	var can []string
	if v.CustomerPlanChanges {
		can = append(can, "change plans")
	}
	if v.CustomerClosing {
		can = append(can, "close their account")
	}
	can = append(can, "update their card in the Stripe portal")
	return strings.Join(can, ", ")
}
