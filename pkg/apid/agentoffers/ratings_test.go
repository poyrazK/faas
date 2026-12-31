package agentoffers_test

// adr: 20261228160000: a run's customer rates it, and strangers see a number
// only when the seller shows it and enough charged customers rated.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentoffers"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (f *fake) RatingsOn(state.Account) bool { return !f.ratingsOff }

func (s fakeStore) RateRun(_ context.Context, _, _, _ string, in agentstore.Rating) (agentstore.Rating, error) {
	if s.f.rateErr == nil {
		s.f.rating = &in
	}
	return in, s.f.rateErr
}

func (s fakeStore) RunRating(context.Context, string, string, string) (*agentstore.Rating, error) {
	return s.f.rating, nil
}

func (s fakeStore) RemoveRating(context.Context, string, string, string) error {
	s.f.rating = nil
	return nil
}

func (s fakeStore) RatingSummaries(context.Context, string, string) (map[string]agentstore.RatingSummary, error) {
	return s.f.sums, nil
}

func (s fakeStore) Offer(_ context.Context, _, agent string) (agentstore.Offer, error) {
	return agentstore.Offer{AgentName: agent}, nil
}

func (s fakeStore) AgentRatings(context.Context, string, string, int) ([]agentstore.AgentRating, error) {
	return []agentstore.AgentRating{{Rating: agentstore.Rating{Comment: "too slow", At: time.Unix(1, 0)}, RunID: "r", TenantID: "t", TenantName: "ada", AgentVersion: 2}}, nil
}

func TestCustomerRatesARun(t *testing.T) {
	put := func(s *agentoffers.Service) func(http.ResponseWriter, *http.Request, state.Account) {
		return s.PutSelfRating
	}
	for name, tc := range map[string]struct {
		body string
		set  func(*fake)
		code int
		want string
	}{
		"good":              {`{"positive":true}`, nil, http.StatusOK, `"positive":true`},
		"bad, with a word":  {`{"positive":false,"comment":" wrong file "}`, nil, http.StatusOK, `"comment":"wrong file"`},
		"a secret":          {`{"positive":false,"comment":"my key is sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789"}`, nil, http.StatusOK, `"positive":false`},
		"no answer":         {`{"comment":"hm"}`, nil, http.StatusBadRequest, "positive"},
		"a long comment":    {`{"positive":true,"comment":"` + strings.Repeat("a", api.AgentRunScoreCommentMaxBytes+1) + `"}`, nil, http.StatusBadRequest, "comment"},
		"a run not over":    {`{"positive":true}`, func(f *fake) { f.rateErr = agentstore.ErrRunNotFinished }, http.StatusConflict, "finished"},
		"somebody else's":   {`{"positive":true}`, func(f *fake) { f.err = agentstore.ErrNotFound }, http.StatusNotFound, ""},
		"not released here": {`{"positive":true}`, func(f *fake) { f.ratingsOff = true }, http.StatusNotFound, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fake{}
			if tc.set != nil {
				tc.set(f)
			}
			rec := asCustomer(f, put, "/", tc.body)
			if rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.want) || (f.rating != nil) != (tc.code == http.StatusOK) {
				t.Fatalf("got %d %s, stored %+v", rec.Code, rec.Body, f.rating)
			}
			if f.rating != nil && strings.Contains(f.rating.Comment, "sk-ant-api03-abcdef") {
				t.Fatalf("stored a secret: %q", f.rating.Comment)
			}
		})
	}
	f := &fake{}
	f.rating = &agentstore.Rating{Positive: true}
	if rec := asCustomer(f, func(s *agentoffers.Service) func(http.ResponseWriter, *http.Request, state.Account) {
		return s.DeleteSelfRating
	}, "/", ""); rec.Code != http.StatusNoContent || f.rating != nil {
		t.Fatalf("taken back = %d %s", rec.Code, rec.Body)
	}
}

func TestPublicPageShowsRatingsOnlyWhenItMay(t *testing.T) {
	for name, tc := range map[string]struct {
		show bool
		off  bool
		sum  agentstore.RatingSummary
		want string
	}{
		"enough customers":  {show: true, sum: agentstore.RatingSummary{Customers: 7, Positive: 6}, want: `"rating":{"customers":7,"positive_percent":85}`},
		"too few customers": {show: true, sum: agentstore.RatingSummary{Customers: api.AgentRatingPublicMinCustomers - 1, Positive: 1}},
		"the seller hides":  {sum: agentstore.RatingSummary{Customers: 7, Positive: 1}},
		"not released":      {show: true, off: true, sum: agentstore.RatingSummary{Customers: 7, Positive: 7}},
	} {
		t.Run(name, func(t *testing.T) {
			f := publicFake()
			f.listed = []agentstore.Offer{{AgentName: "triage", OfferSpec: agentstore.OfferSpec{Title: "Triage", PricingModel: api.AgentPricingPerRun}}}
			f.public.ShowRatings, f.ratingsOff, f.sums = tc.show, tc.off, map[string]agentstore.RatingSummary{"triage": tc.sum}
			rec := stranger(publicService(f).PublicListing, http.MethodGet, "/?seller=acme", "")
			if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"rating"`) != (tc.want != "") || !strings.Contains(rec.Body.String(), tc.want) {
				t.Fatalf("listing = %d %s, want %q", rec.Code, rec.Body, tc.want)
			}
		})
	}
}

func TestSellerReadsRatings(t *testing.T) {
	f := publicFake()
	f.sums = map[string]agentstore.RatingSummary{"triage": {Customers: 2, Positive: 1}}
	f.public.ShowRatings = true
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.SetPathValue("agent", "triage")
	rec := httptest.NewRecorder()
	publicService(f).ListRatings(rec, req, state.Account{ID: "seller", Plan: api.PlanPro})
	for _, want := range []string{`"summary":{"customers":2,"positive_percent":50}`, `"public":false`, `"comment":"too slow"`, `"customer":"ada"`, `"agent_version":2`} {
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("ratings = %d %s, want %s", rec.Code, rec.Body, want)
		}
	}
}
