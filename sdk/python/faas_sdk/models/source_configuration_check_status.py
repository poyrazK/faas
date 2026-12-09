from typing import Literal

SourceConfigurationCheckStatus = Literal["missing", "not_ready", "present", "unknown"]

SOURCE_CONFIGURATION_CHECK_STATUS_VALUES: set[SourceConfigurationCheckStatus] = {
    "missing",
    "not_ready",
    "present",
    "unknown",
}


def check_source_configuration_check_status(value: str) -> SourceConfigurationCheckStatus:
    if value in SOURCE_CONFIGURATION_CHECK_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {SOURCE_CONFIGURATION_CHECK_STATUS_VALUES!r}")
