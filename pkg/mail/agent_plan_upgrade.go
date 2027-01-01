package mail

import (
	"fmt"
	"time"
)

// AgentPlanUpgradeBody tells an account that an agent used its plan mandate
// (ADR-20261225143614 §2). price is the new plan's monthly price before tax.
func AgentPlanUpgradeBody(agent, fromPlan, toPlan, price string, at time.Time) (subject, body string) {
	name := oneLine(agent)
	if name == "" {
		name = "An agent"
	}
	subject = fmt.Sprintf("An agent upgraded your Gregale plan to %s", oneLine(toPlan))
	body = fmt.Sprintf(`Hi,

At %s, your agent "%s" upgraded your Gregale plan from %s to %s:
%s a month before tax. You allowed this with a plan mandate, so it did not
ask first.

To go back, run "gregale billing plan %s". The lower plan starts at the end
of the billing period, and no agent can upgrade it again without asking.

To stop only this agent, run "gregale mcp connection list" to find its id,
then "gregale mcp connection mandate set ID --clear".

— Gregale
`, mailTime(at), name, oneLine(fromPlan), oneLine(toPlan), oneLine(price), oneLine(fromPlan))
	return subject, body
}
