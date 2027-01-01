from typing import Literal

GetSandboxSessionRunSteps = Literal["1"]

GET_SANDBOX_SESSION_RUN_STEPS_VALUES: set[GetSandboxSessionRunSteps] = {
    "1",
}


def check_get_sandbox_session_run_steps(value: str) -> GetSandboxSessionRunSteps:
    if value in GET_SANDBOX_SESSION_RUN_STEPS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GET_SANDBOX_SESSION_RUN_STEPS_VALUES!r}")
