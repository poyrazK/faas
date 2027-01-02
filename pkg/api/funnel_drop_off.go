package api

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
	"time"
)

// InsightFunnelDropOffRequest is POST .../insights/funnel/drop-off: what the
// customers who reached Step (from 1) and missed the next one did instead.
type InsightFunnelDropOffRequest struct {
	Funnel InsightFunnelRequest `json:"funnel"`
	Step   int                  `json:"step"`
	// AccountsFor also lists the accounts whose next event was this one; ""
	// selects those that sent nothing more.
	AccountsFor *string `json:"accounts_for,omitempty"`
	After       string  `json:"after,omitempty"`
}

// InsightFunnelDropOffPath is one next event; Event is "" for accounts that
// sent nothing more.
type InsightFunnelDropOffPath struct {
	Event    string `json:"event"`
	Accounts int64  `json:"accounts"`
}

// InsightFunnelDropOffResult answers InsightFunnelDropOffRequest.
type InsightFunnelDropOffResult struct {
	From        time.Time                  `json:"from"`
	Until       time.Time                  `json:"until"`
	Total       int                        `json:"total"`
	OpenWindows int                        `json:"open_windows"`
	Truncated   bool                       `json:"truncated"`
	Paths       []InsightFunnelDropOffPath `json:"paths"`
	AccountPage *InsightFunnelAccountsPage `json:"account_page,omitempty"`
}

// InsightFunnelAccountEvent is one funnel step an account completed.
type InsightFunnelAccountEvent struct {
	Step  int       `json:"step"`
	Event string    `json:"event"`
	At    time.Time `json:"at"`
}

// InsightFunnelFollowingEvent is an account's next event after its last step.
type InsightFunnelFollowingEvent struct {
	Event string    `json:"event"`
	At    time.Time `json:"at"`
}

// InsightFunnelAccount is one customer behind a funnel number.
type InsightFunnelAccount struct {
	CustomerID   string                       `json:"customer_id"`
	Name         string                       `json:"name,omitempty"`
	ExternalRef  string                       `json:"external_ref,omitempty"`
	Breakdown    string                       `json:"breakdown,omitempty"`
	WindowEndsAt time.Time                    `json:"window_ends_at"`
	Events       []InsightFunnelAccountEvent  `json:"events"`
	NextEvent    *InsightFunnelFollowingEvent `json:"next_event,omitempty"`
	ElapsedMS    *float64                     `json:"elapsed_ms,omitempty"`
}

// InsightFunnelAccountsPage is a page of accounts in customer ID order.
type InsightFunnelAccountsPage struct {
	From       time.Time              `json:"from"`
	Until      time.Time              `json:"until"`
	AsOf       time.Time              `json:"as_of"`
	Total      int                    `json:"total"`
	Accounts   []InsightFunnelAccount `json:"accounts"`
	NextCursor string                 `json:"next_cursor,omitempty"`
	Truncated  bool                   `json:"truncated"`
}

// funnelDropOffStep is a step (from 1) and how many units did not reach the
// next one, counting those that still have time.
type funnelDropOffStep struct {
	step int
	lost int64
}

// dropOffSteps are the steps that lost units, most first.
func (f InsightFunnel) dropOffSteps() []funnelDropOffStep {
	var out []funnelDropOffStep
	for i := 1; i < len(f.Steps); i++ {
		if lost := f.Steps[i-1].Units - f.Steps[i].Units; lost > 0 {
			out = append(out, funnelDropOffStep{step: i, lost: lost})
		}
	}
	slices.SortStableFunc(out, func(a, b funnelDropOffStep) int { return cmp.Compare(b.lost, a.lost) })
	return out
}

// closedFunnel gives a funnel without From one that reaches a full window
// past the last 7 days. A customer counts as lost only once their window has
// closed, so in the plain 7-day default with a 7-day window nobody is.
func closedFunnel(f InsightFunnelRequest, now time.Time) InsightFunnelRequest {
	window := AnalyticsFunnelDefaultWindow
	if f.Window != "" {
		w, err := time.ParseDuration(f.Window)
		if err != nil || w < AnalyticsFunnelMinWindow || w > AnalyticsFunnelMaxWindow {
			return f // the API says what is wrong with it
		}
		window = w
	}
	if f.From == nil {
		until := now
		if f.Until != nil {
			until = *f.Until
		}
		from := until.UTC().Add(-window).AddDate(0, 0, -7)
		f.From = &from
	}
	return f
}

// ProjectInsightFunnelDropOff ranks what customers did instead of a
// funnel's next step. Without From it covers the customers of the 7 days
// before the last full window. A Step of 0 picks the step that lost the most
// customers for good and returns it; it is 0 when every customer went on.
func (c *Client) ProjectInsightFunnelDropOff(ctx context.Context, project, environment string, req InsightFunnelDropOffRequest) (int, InsightFunnelDropOffResult, error) {
	req.Funnel = closedFunnel(req.Funnel, time.Now())
	if req.Step != 0 {
		out, err := c.funnelDropOff(ctx, project, environment, req)
		return req.Step, out, err
	}
	funnel, err := c.ProjectInsightFunnel(ctx, project, environment, req.Funnel)
	if err != nil {
		return 0, InsightFunnelDropOffResult{}, err
	}
	// Every step is read over one range.
	req.Funnel.From, req.Funnel.Until = &funnel.From, &funnel.Until
	best, out := 0, InsightFunnelDropOffResult{From: funnel.From, Until: funnel.Until, Truncated: funnel.Truncated, Paths: []InsightFunnelDropOffPath{}}
	for _, s := range funnel.dropOffSteps() {
		if best != 0 && int64(out.Total) >= s.lost {
			break // no later step can have lost more
		}
		req.Step = s.step
		got, err := c.funnelDropOff(ctx, project, environment, req)
		if err != nil {
			return s.step, InsightFunnelDropOffResult{}, err
		}
		if best == 0 || got.Total > out.Total {
			best, out = s.step, got
		}
	}
	return best, out, nil
}

func (c *Client) funnelDropOff(ctx context.Context, project, environment string, req InsightFunnelDropOffRequest) (InsightFunnelDropOffResult, error) {
	var out InsightFunnelDropOffResult
	err := c.do(ctx, http.MethodPost, insightsPath(project, environment)+"/funnel/drop-off", req, &out)
	return out, err
}

// ProjectInsightEventAccounts lists the customers who sent an event. Without
// From or Until it covers the last seven days by the server's clock.
func (c *Client) ProjectInsightEventAccounts(ctx context.Context, project, environment string, req InsightEventAccountsRequest) (InsightEventAccountsPage, error) {
	if req.From.IsZero() && !req.Until.IsZero() {
		req.From = req.Until.Add(-InsightEventAccountsMaxRange)
	}
	if req.Until.IsZero() {
		// The route takes only exact bounds and refuses one in its future, so
		// a caller whose clock is ahead cannot fill them in.
		q := url.Values{"event": {req.Event}}
		if !req.From.IsZero() {
			q.Set("from", req.From.UTC().Format(time.RFC3339))
		}
		series, err := c.ProjectInsightEvents(ctx, project, environment, q)
		if err != nil {
			return InsightEventAccountsPage{}, err
		}
		req.From, req.Until = series.From, series.Until
		// "7 days ago" by the caller's clock is a moment more than 7 days here.
		if over := req.Until.Sub(req.From) - InsightEventAccountsMaxRange; over > 0 && over < time.Minute {
			req.From = req.From.Add(over)
		}
	}
	return c.PostProjectInsightEventAccounts(ctx, project, environment, req)
}
