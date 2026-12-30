package main

import (
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// runFanoutSwitch decides whether the agent runs that workflows and triggers
// admit may fan out as their version declares (ADR-20261224162000).
func runFanoutSwitch(flags *platformflags.Set) func(accountID string, plan api.Plan) bool {
	return func(accountID string, plan api.Plan) bool {
		return flags.Enabled(platformflags.AgentRunFanout, platformflags.Subject{AccountID: accountID, Plan: string(plan)})
	}
}
