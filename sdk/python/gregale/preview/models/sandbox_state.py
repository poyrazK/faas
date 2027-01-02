from typing import Literal

SandboxState = Literal[
    "closed", "expired", "failed", "frozen", "paused", "pausing", "queued", "ready", "resuming", "starting"
]

SANDBOX_STATE_VALUES: set[SandboxState] = {
    "closed",
    "expired",
    "failed",
    "frozen",
    "paused",
    "pausing",
    "queued",
    "ready",
    "resuming",
    "starting",
}


def check_sandbox_state(value: str) -> SandboxState:
    if value in SANDBOX_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {SANDBOX_STATE_VALUES!r}")
