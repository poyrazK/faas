package main

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261229103500 §4 — a trigger starts a team only while everything its
// mission needs is on.
func TestTeamsSwitch(t *testing.T) {
	needed := []string{platformflags.AgentMissions, platformflags.AgentMissionTasks, platformflags.AgentTeams, platformflags.AgentMissionWorkers}
	allowed := func(off string) bool {
		flags := map[string]platformflags.Definition{}
		for _, key := range needed {
			flags[key] = platformflags.Definition{Enabled: true, Default: key != off}
		}
		return teamsSwitch(platformflags.NewSet(flags))(state.Account{ID: "a", Plan: api.PlanPro}, state.App{OrgID: "o"})
	}
	if !allowed("") {
		t.Error("teams are off with every flag on")
	}
	for _, off := range needed {
		if allowed(off) {
			t.Errorf("teams start without %s", off)
		}
	}
}
