from typing import Literal

ExecutionResponseStartPath = Literal["cold_boot", "template"]

EXECUTION_RESPONSE_START_PATH_VALUES: set[ExecutionResponseStartPath] = {
    "cold_boot",
    "template",
}


def check_execution_response_start_path(value: str) -> ExecutionResponseStartPath:
    if value in EXECUTION_RESPONSE_START_PATH_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {EXECUTION_RESPONSE_START_PATH_VALUES!r}")
