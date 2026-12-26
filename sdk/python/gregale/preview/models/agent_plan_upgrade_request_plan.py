from typing import Literal

AgentPlanUpgradeRequestPlan = Literal["hobby", "pro", "scale"]

AGENT_PLAN_UPGRADE_REQUEST_PLAN_VALUES: set[AgentPlanUpgradeRequestPlan] = {
    "hobby",
    "pro",
    "scale",
}


def check_agent_plan_upgrade_request_plan(value: str) -> AgentPlanUpgradeRequestPlan:
    if value in AGENT_PLAN_UPGRADE_REQUEST_PLAN_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AGENT_PLAN_UPGRADE_REQUEST_PLAN_VALUES!r}")
