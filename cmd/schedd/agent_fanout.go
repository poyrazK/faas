package main

import (
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// runFanoutSwitch decides whether the agent runs that workflows and triggers
// admit may fan out as their version declares (ADR-20261224162000).
func runFanoutSwitch(flags *platformflags.Set) func(accountID string, plan api.Plan) bool {
	return func(accountID string, plan api.Plan) bool {
		return flags.Enabled(platformflags.AgentRunFanout, platformflags.Subject{AccountID: accountID, Plan: string(plan)})
	}
}

// teamsSwitch reports whether an app's agent teams may start from a trigger.
// It needs the flags a start by hand needs, and the one that lets the
// mission's hosted agents work: without it nobody would.
func teamsSwitch(flags *platformflags.Set) func(acct state.Account, app state.App) bool {
	return func(acct state.Account, app state.App) bool {
		subject := platformflags.Subject{AccountID: acct.ID, Plan: string(acct.Plan), OrgID: app.OrgID}
		for _, flag := range []string{platformflags.AgentMissions, platformflags.AgentMissionTasks, platformflags.AgentTeams} {
			if !flags.Enabled(flag, subject) {
				return false
			}
		}
		// Whose runs may take tasks is asked about the account alone, as in apid.
		subject.OrgID = ""
		return flags.Enabled(platformflags.AgentMissionWorkers, subject)
	}
}
