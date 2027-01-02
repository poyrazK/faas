from typing import Literal

SandboxDesktopRunState = Literal[
    "acting", "cancelled", "failed", "queued", "succeeded", "thinking", "waiting_for_person"
]

SANDBOX_DESKTOP_RUN_STATE_VALUES: set[SandboxDesktopRunState] = {
    "acting",
    "cancelled",
    "failed",
    "queued",
    "succeeded",
    "thinking",
    "waiting_for_person",
}


def check_sandbox_desktop_run_state(value: str) -> SandboxDesktopRunState:
    if value in SANDBOX_DESKTOP_RUN_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {SANDBOX_DESKTOP_RUN_STATE_VALUES!r}")
