from typing import Literal

AgentPlanMandateRequestMaxPlan = Literal["hobby", "pro", "scale"]

AGENT_PLAN_MANDATE_REQUEST_MAX_PLAN_VALUES: set[AgentPlanMandateRequestMaxPlan] = {
    "hobby",
    "pro",
    "scale",
}


def check_agent_plan_mandate_request_max_plan(value: str) -> AgentPlanMandateRequestMaxPlan:
    if value in AGENT_PLAN_MANDATE_REQUEST_MAX_PLAN_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AGENT_PLAN_MANDATE_REQUEST_MAX_PLAN_VALUES!r}")
