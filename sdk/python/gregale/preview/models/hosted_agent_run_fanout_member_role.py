from typing import Literal

HostedAgentRunFanoutMemberRole = Literal["candidate", "judge", "test"]

HOSTED_AGENT_RUN_FANOUT_MEMBER_ROLE_VALUES: set[HostedAgentRunFanoutMemberRole] = {
    "candidate",
    "judge",
    "test",
}


def check_hosted_agent_run_fanout_member_role(value: str) -> HostedAgentRunFanoutMemberRole:
    if value in HOSTED_AGENT_RUN_FANOUT_MEMBER_ROLE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {HOSTED_AGENT_RUN_FANOUT_MEMBER_ROLE_VALUES!r}")
