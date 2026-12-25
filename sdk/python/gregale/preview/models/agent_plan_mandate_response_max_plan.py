from typing import Literal

AgentPlanMandateResponseMaxPlan = Literal["hobby", "pro", "scale"]

AGENT_PLAN_MANDATE_RESPONSE_MAX_PLAN_VALUES: set[AgentPlanMandateResponseMaxPlan] = {
    "hobby",
    "pro",
    "scale",
}


def check_agent_plan_mandate_response_max_plan(value: str) -> AgentPlanMandateResponseMaxPlan:
    if value in AGENT_PLAN_MANDATE_RESPONSE_MAX_PLAN_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AGENT_PLAN_MANDATE_RESPONSE_MAX_PLAN_VALUES!r}")
