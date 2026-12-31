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
// apid asks the same flag, and the ones it needs, for a start by hand.
func teamsSwitch(flags *platformflags.Set) func(acct state.Account, app state.App) bool {
	return func(acct state.Account, app state.App) bool {
		return flags.Enabled(platformflags.AgentTeams, platformflags.Subject{AccountID: acct.ID, Plan: string(acct.Plan), OrgID: app.OrgID})
	}
}
