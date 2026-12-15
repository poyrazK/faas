from typing import Literal

SourceConfigurationPreflightStatus = Literal["blocked", "ready", "unknown"]

SOURCE_CONFIGURATION_PREFLIGHT_STATUS_VALUES: set[SourceConfigurationPreflightStatus] = {
    "blocked",
    "ready",
    "unknown",
}


def check_source_configuration_preflight_status(value: str) -> SourceConfigurationPreflightStatus:
    if value in SOURCE_CONFIGURATION_PREFLIGHT_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {SOURCE_CONFIGURATION_PREFLIGHT_STATUS_VALUES!r}")
