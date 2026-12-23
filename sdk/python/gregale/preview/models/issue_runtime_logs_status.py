from typing import Literal

IssueRuntimeLogsStatus = Literal["attached", "none", "pending"]

ISSUE_RUNTIME_LOGS_STATUS_VALUES: set[IssueRuntimeLogsStatus] = {
    "attached",
    "none",
    "pending",
}


def check_issue_runtime_logs_status(value: str) -> IssueRuntimeLogsStatus:
    if value in ISSUE_RUNTIME_LOGS_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ISSUE_RUNTIME_LOGS_STATUS_VALUES!r}")
