from typing import Literal

AIAgentTrialJobReportAction = Literal["consider_manual_canary", "hold", "inconclusive"]

AI_AGENT_TRIAL_JOB_REPORT_ACTION_VALUES: set[AIAgentTrialJobReportAction] = {
    "consider_manual_canary",
    "hold",
    "inconclusive",
}


def check_ai_agent_trial_job_report_action(value: str) -> AIAgentTrialJobReportAction:
    if value in AI_AGENT_TRIAL_JOB_REPORT_ACTION_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AI_AGENT_TRIAL_JOB_REPORT_ACTION_VALUES!r}")
