from typing import Literal

AccountTraceAgentRunRelation = Literal["own", "started"]

ACCOUNT_TRACE_AGENT_RUN_RELATION_VALUES: set[AccountTraceAgentRunRelation] = {
    "own",
    "started",
}


def check_account_trace_agent_run_relation(value: str) -> AccountTraceAgentRunRelation:
    if value in ACCOUNT_TRACE_AGENT_RUN_RELATION_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ACCOUNT_TRACE_AGENT_RUN_RELATION_VALUES!r}")
