from typing import Literal

GetSandboxSessionRunState = Literal[
    "acting", "cancelled", "failed", "queued", "succeeded", "thinking", "waiting_for_person"
]

GET_SANDBOX_SESSION_RUN_STATE_VALUES: set[GetSandboxSessionRunState] = {
    "acting",
    "cancelled",
    "failed",
    "queued",
    "succeeded",
    "thinking",
    "waiting_for_person",
}


def check_get_sandbox_session_run_state(value: str) -> GetSandboxSessionRunState:
    if value in GET_SANDBOX_SESSION_RUN_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GET_SANDBOX_SESSION_RUN_STATE_VALUES!r}")
