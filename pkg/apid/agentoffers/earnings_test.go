package agentoffers_test

// adr: 20270102120000: a seller sees what its agents earn and cost, and the
// customers that cost more than they pay first.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentoffers"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// earningExtras is what the fake store earned, and the query it got.
type earningExtras struct {
	earned  []agentstore.Earnings
	earning string
}

func (s fakeStore) AgentEarnings(_ context.Context, _, agent string, since, until time.Time) ([]agentstore.Earnings, error) {
	s.f.earning = fmt.Sprint(agent, " ", since.Format(time.DateOnly), " ", until.Format(time.DateOnly))
	return s.f.earned, nil
}

func seller(serve func(http.ResponseWriter, *http.Request, state.Account), target, agent string, out any) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.SetPathValue("agent", agent)
	rec := httptest.NewRecorder()
	serve(rec, req, state.Account{ID: "seller", Plan: api.PlanPro})
	if rec.Code == http.StatusOK {
		_ = json.Unmarshal(rec.Body.Bytes(), out)
	}
	return rec
}

func TestSellerReadsEarnings(t *testing.T) {
	const gbHour = 1024 * 3_600_000
	compute := api.AgentRunComputeCostMillicents(gbHour)
	f := publicFake()
	f.sums = map[string]agentstore.RatingSummary{"triage": {Customers: 2, Positive: 1}}
	f.offers = []agentstore.Offer{{AgentName: "triage"}, {AgentName: "unused"}}
	f.earned = []agentstore.Earnings{
		{AgentID: "1", AgentName: "triage", Deleted: true, Runs: 1, Customers: 1, AICostMillicents: 7},
		{AgentID: "2", AgentName: "triage", Runs: 3, Customers: 2, Charged: 2, Trial: 1, RevenueMillicents: 90_000, WaivedMillicents: 5, AICostMillicents: 40_000, BillableMBMS: gbHour},
	}
	var list api.AgentEarningsList
	rec := seller(publicService(f).ListEarnings, "/?month=2026-12", "", &list)
	if rec.Code != http.StatusOK || f.earning != " 2026-12-01 2027-01-01" || list.Month != "2026-12" || list.Currency != "USD" || len(list.Items) != 3 {
		t.Fatalf("list = %d %s, asked %q", rec.Code, rec.Body, f.earning)
	}
	best, deleted, unused := list.Items[0], list.Items[1], list.Items[2]
	if best.Agent != "triage" || best.Deleted || compute == 0 || best.ComputeCostMillicents != compute || best.MarginMillicents != 50_000-compute ||
		best.Rating == nil || *best.Rating != (api.PublicAgentRating{Customers: 2, PositivePercent: 50}) {
		t.Fatalf("best = %+v", best)
	}
	if !deleted.Deleted || deleted.MarginMillicents != -7 || deleted.Rating != nil {
		t.Fatalf("deleted = %+v; the rating belongs to the agent with the name now", deleted)
	}
	if unused.Agent != "unused" || unused.Runs != 0 {
		t.Fatalf("unused = %+v", unused)
	}
	if list.Total.Runs != 4 || list.Total.MarginMillicents != 50_000-compute-7 || list.Total.WaivedMillicents != 5 {
		t.Fatalf("total = %+v", list.Total)
	}

	f.ratingsOff = true
	if seller(publicService(f).ListEarnings, "/", "", &list); list.Month != time.Now().UTC().Format("2006-01") {
		t.Fatalf("by default the month is %q", list.Month)
	}
	rec = seller(publicService(f).ListEarnings, "/?month=2026-12", "", &list)
	if list = (api.AgentEarningsList{}); json.Unmarshal(rec.Body.Bytes(), &list) != nil || list.Items[0].Rating != nil {
		t.Fatalf("ratings are off, but the list has one: %s", rec.Body)
	}
	if rec = seller(publicService(f).ListEarnings, "/?month=december", "", nil); rec.Code != http.StatusBadRequest && rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a month that is none = %d", rec.Code)
	}
}

func TestSellerReadsOneAgentsEarnings(t *testing.T) {
	f := publicFake()
	for i := range api.AgentEarningsCustomersMax + 1 {
		f.earned = append(f.earned, agentstore.Earnings{AgentName: "triage", TenantID: fmt.Sprintf("t%03d", i), TenantName: "ada", Runs: 1, Customers: 1, RevenueMillicents: int64(1000 - i)})
	}
	var out api.AgentEarningsReport
	rec := seller(publicService(f).GetEarnings, "/?month=2026-02", "triage", &out)
	if rec.Code != http.StatusOK || f.earning != "triage 2026-02-01 2026-03-01" || len(out.Items) != api.AgentEarningsCustomersMax {
		t.Fatalf("report = %d, %d customers, asked %q", rec.Code, len(out.Items), f.earning)
	}
	if out.Agent != "triage" || out.Customers != api.AgentEarningsCustomersMax+1 || out.Runs != out.Customers || out.Items[0].TenantID != "t100" || out.Items[0].MarginMillicents != 900 {
		t.Fatalf("report = %+v, first %+v", out.AgentEarnings, out.Items[0])
	}

	f.earned = nil
	if rec = seller(publicService(f).GetEarnings, "/", "triage", &out); rec.Code != http.StatusOK {
		t.Fatalf("an offered agent without runs = %d %s", rec.Code, rec.Body)
	}
	if rec = seller((&agentoffers.Service{Host: noOffer{f}}).GetEarnings, "/", "triage", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("an agent that is not offered = %d %s", rec.Code, rec.Body)
	}
}

// noOffer is a host whose agents are not offered.
type noOffer struct{ *fake }

func (n noOffer) Offers() agentoffers.Store { return noOfferStore{fakeStore{f: n.fake}} }

type noOfferStore struct{ fakeStore }

func (noOfferStore) Offer(context.Context, string, string) (agentstore.Offer, error) {
	return agentstore.Offer{}, agentstore.ErrOfferNotFound
}
