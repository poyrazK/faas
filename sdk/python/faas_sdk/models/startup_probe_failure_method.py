from typing import Literal

StartupProbeFailureMethod = Literal["GET"]

STARTUP_PROBE_FAILURE_METHOD_VALUES: set[StartupProbeFailureMethod] = {
    "GET",
}


def check_startup_probe_failure_method(value: str) -> StartupProbeFailureMethod:
    if value in STARTUP_PROBE_FAILURE_METHOD_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {STARTUP_PROBE_FAILURE_METHOD_VALUES!r}")
