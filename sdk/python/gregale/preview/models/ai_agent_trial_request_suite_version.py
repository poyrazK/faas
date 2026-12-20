from typing import Literal

AIAgentTrialRequestSuiteVersion = Literal[1]

AI_AGENT_TRIAL_REQUEST_SUITE_VERSION_VALUES: set[AIAgentTrialRequestSuiteVersion] = {
    1,
}


def check_ai_agent_trial_request_suite_version(value: int) -> AIAgentTrialRequestSuiteVersion:
    if value in AI_AGENT_TRIAL_REQUEST_SUITE_VERSION_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AI_AGENT_TRIAL_REQUEST_SUITE_VERSION_VALUES!r}")
