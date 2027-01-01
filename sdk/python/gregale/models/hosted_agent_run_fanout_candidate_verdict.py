from typing import Literal

HostedAgentRunFanoutCandidateVerdict = Literal["failed", "passed", "stopped"]

HOSTED_AGENT_RUN_FANOUT_CANDIDATE_VERDICT_VALUES: set[HostedAgentRunFanoutCandidateVerdict] = {
    "failed",
    "passed",
    "stopped",
}


def check_hosted_agent_run_fanout_candidate_verdict(value: str) -> HostedAgentRunFanoutCandidateVerdict:
    if value in HOSTED_AGENT_RUN_FANOUT_CANDIDATE_VERDICT_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {HOSTED_AGENT_RUN_FANOUT_CANDIDATE_VERDICT_VALUES!r}")
