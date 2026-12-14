from typing import Literal

ReleaseAutomationMode = Literal["disabled", "enabled", "paused"]

RELEASE_AUTOMATION_MODE_VALUES: set[ReleaseAutomationMode] = {
    "disabled",
    "enabled",
    "paused",
}


def check_release_automation_mode(value: str) -> ReleaseAutomationMode:
    if value in RELEASE_AUTOMATION_MODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_AUTOMATION_MODE_VALUES!r}")
