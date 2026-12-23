from typing import Literal

HostedAgentDecisionDecision = Literal["approve", "deny"]

HOSTED_AGENT_DECISION_DECISION_VALUES: set[HostedAgentDecisionDecision] = {
    "approve",
    "deny",
}


def check_hosted_agent_decision_decision(value: str) -> HostedAgentDecisionDecision:
    if value in HOSTED_AGENT_DECISION_DECISION_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {HOSTED_AGENT_DECISION_DECISION_VALUES!r}")
