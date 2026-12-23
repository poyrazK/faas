from typing import Literal

AIAgentTrialJobReportSource = Literal["model_simulation"]

AI_AGENT_TRIAL_JOB_REPORT_SOURCE_VALUES: set[AIAgentTrialJobReportSource] = {
    "model_simulation",
}


def check_ai_agent_trial_job_report_source(value: str) -> AIAgentTrialJobReportSource:
    if value in AI_AGENT_TRIAL_JOB_REPORT_SOURCE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AI_AGENT_TRIAL_JOB_REPORT_SOURCE_VALUES!r}")
