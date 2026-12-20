from typing import Literal

AIAgentTrialJobState = Literal["done", "interrupted", "pending", "ready", "running"]

AI_AGENT_TRIAL_JOB_STATE_VALUES: set[AIAgentTrialJobState] = {
    "done",
    "interrupted",
    "pending",
    "ready",
    "running",
}


def check_ai_agent_trial_job_state(value: str) -> AIAgentTrialJobState:
    if value in AI_AGENT_TRIAL_JOB_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AI_AGENT_TRIAL_JOB_STATE_VALUES!r}")
