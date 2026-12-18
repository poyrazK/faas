from typing import Literal

IssueRuntimeLogLineStream = Literal["stderr", "stdout"]

ISSUE_RUNTIME_LOG_LINE_STREAM_VALUES: set[IssueRuntimeLogLineStream] = {
    "stderr",
    "stdout",
}


def check_issue_runtime_log_line_stream(value: str) -> IssueRuntimeLogLineStream:
    if value in ISSUE_RUNTIME_LOG_LINE_STREAM_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ISSUE_RUNTIME_LOG_LINE_STREAM_VALUES!r}")
