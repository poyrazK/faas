package outbound

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

const stoppedMission = "2f1d6c1e-8f0b-4e0e-9d57-6b1f0e7a9c11"

// missionStopsStub answers for stoppedMission and for every run.
type missionStopsStub struct {
	code, runCode string
	err           error
	accounts      []string
	noted         []string
}

func (s *missionStopsStub) TaggedMissionStop(_ context.Context, account, mission string) (string, error) {
	s.accounts = append(s.accounts, account)
	if s.err != nil || mission != stoppedMission {
		return "", s.err
	}
	return s.code, nil
}

func (s *missionStopsStub) RunMissionStop(_ context.Context, account, _ string) (string, error) {
	s.accounts = append(s.accounts, account)
	return s.runCode, s.err
}

func (s *missionStopsStub) NoteRunStopped(ctx context.Context, _, run, code string, byTag bool) error {
	if byTag {
		code = "tagged " + code
	}
	s.noted = append(s.noted, run+" "+code)
	return ctx.Err()
}

func stopMissions(h *Handler, s *missionStopsStub, on bool) {
	h.MissionStops, h.MissionStopEnabled = s, func(string, api.Plan) bool { return on }
}

// adr: 20261225073835 §6 — a call tagged with a mission stops with it.
func TestTaggedCallsStopWithTheirMission(t *testing.T) {
	tag := "mission=" + stoppedMission
	for name, tc := range map[string]struct {
		stub missionStopsStub
		off  bool
		tags string
		want string // the rejection code; empty when the provider is called
	}{
		"budget reached":   {stub: missionStopsStub{code: api.CodeAgentMissionBudgetReached}, tags: "role=fix, " + tag, want: api.CodeAgentMissionBudgetReached},
		"ended":            {stub: missionStopsStub{code: api.CodeAgentMissionClosed}, tags: tag, want: api.CodeAgentMissionClosed},
		"open":             {tags: tag},
		"another mission":  {stub: missionStopsStub{code: api.CodeAgentMissionClosed}, tags: "mission=" + uuid.NewString()},
		"no mission ID":    {stub: missionStopsStub{code: api.CodeAgentMissionClosed}, tags: "mission=nightly"},
		"untagged":         {stub: missionStopsStub{code: api.CodeAgentMissionClosed}},
		"state unreadable": {stub: missionStopsStub{code: api.CodeAgentMissionClosed, err: errors.New("down")}, tags: tag},
		"flag off":         {stub: missionStopsStub{code: api.CodeAgentMissionClosed}, tags: tag, off: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTagFixture(t, nil)
			stopMissions(f.handler, &tc.stub, !tc.off)
			var tags []string
			if tc.tags != "" {
				tags = []string{tc.tags}
			}
			got := f.call(tags...)
			if tc.want == "" {
				if got.Code != http.StatusOK || len(f.headers) != 1 {
					t.Fatalf("call = %d %s", got.Code, got.Body)
				}
				return
			}
			if got.Code != http.StatusForbidden || got.Header().Get("X-Gregale-Outbound-Rejection") != tc.want ||
				got.Header().Get(ShouldRetryHeader) != "false" || !strings.Contains(got.Body.String(), tc.want) || len(f.headers) != 0 {
				t.Fatalf("call = %d %v %s, provider calls %d", got.Code, got.Header(), got.Body, len(f.headers))
			}
			if !slices.Equal(tc.stub.accounts, []string{f.token.AccountID}) || len(tc.stub.noted) != 0 {
				t.Fatalf("asked for %v, noted %v", tc.stub.accounts, tc.stub.noted)
			}
		})
	}
}

// A hosted run needs no tag. The refusal is noted, so the run's end names it.
func TestRunCallsStopWithTheirMission(t *testing.T) {
	handler, _, _, ledger := agentRunHandler(t, true)
	stub := &missionStopsStub{runCode: api.CodeAgentMissionBudgetReached}
	stopMissions(handler, stub, true)
	resp := agentRunCall(handler, "")
	if resp.Code != http.StatusForbidden || resp.Header().Get("X-Gregale-Outbound-Rejection") != api.CodeAgentMissionBudgetReached {
		t.Fatalf("call = %d %s", resp.Code, resp.Body)
	}
	if len(ledger.reserves) != 0 || !slices.Equal(stub.noted, []string{"run-1 " + api.CodeAgentMissionBudgetReached}) {
		t.Fatalf("reserves %v, noted %v", ledger.reserves, stub.noted)
	}
	stub.runCode = ""
	if resp = agentRunCall(handler, ""); resp.Code != http.StatusOK || len(stub.noted) != 1 {
		t.Fatalf("after a raise = %d %s, noted %v", resp.Code, resp.Body, stub.noted)
	}
}

// A run stopped only by the mission its call names doesn't work for it, and a
// client that already left doesn't lose the record.
func TestRunStopKeepsWhoseMissionItWas(t *testing.T) {
	run := &AgentRunIdentity{RunID: "run-1"}
	for name, tc := range map[string]struct {
		stub missionStopsStub
		want string
	}{
		"its own":      {missionStopsStub{runCode: api.CodeAgentMissionClosed, code: api.CodeAgentMissionBudgetReached}, "run-1 mission_closed"},
		"only the tag": {missionStopsStub{code: api.CodeAgentMissionBudgetReached}, "run-1 tagged mission_budget_reached"},
	} {
		h := &Handler{}
		stopMissions(h, &tc.stub, true)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		r := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx)
		if h.admitMissionCall(httptest.NewRecorder(), r, Integration{}, run, []string{"mission=" + stoppedMission}, "llm") ||
			!slices.Equal(tc.stub.noted, []string{tc.want}) {
			t.Errorf("%s: noted %v, want %s", name, tc.stub.noted, tc.want)
		}
	}
}

// A call that costs nothing goes on, so an agent can still read its work.
func TestFreeCallsOutliveTheirMission(t *testing.T) {
	f := newTagFixture(t, nil)
	stub := &missionStopsStub{code: api.CodeAgentMissionClosed}
	stopMissions(f.handler, stub, true)
	req := httptest.NewRequest(http.MethodGet, "/i/llm/v1/models", nil)
	req.Header.Set(api.OutboundAITagsHeader, "mission="+stoppedMission)
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, req.WithContext(withAccessToken(req.Context(), f.token)))
	if len(stub.accounts) != 0 || w.Header().Get("X-Gregale-Outbound-Rejection") == api.CodeAgentMissionClosed {
		t.Fatalf("a free call = %d %s, asked %v", w.Code, w.Body, stub.accounts)
	}
}

// agent_missions may be released by organization, which the gateway doesn't
// know, so the stop doesn't wait for it.
func TestMissionModelStopNeedsOnlyItsFlag(t *testing.T) {
	for _, on := range []bool{true, false} {
		flags := platformflags.NewSet(map[string]platformflags.Definition{
			platformflags.AgentMissions:         {Enabled: true, Default: false},
			platformflags.AgentMissionModelStop: {Enabled: on, Default: on},
		}).Snapshot()
		if got := MissionModelStopEnabled(flags, uuid.NewString(), api.PlanPro); got != on {
			t.Errorf("flag %t: %t", on, got)
		}
	}
}
