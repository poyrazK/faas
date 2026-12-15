from typing import Literal

ReleaseAutomationRollout = Literal["balanced", "direct"]

RELEASE_AUTOMATION_ROLLOUT_VALUES: set[ReleaseAutomationRollout] = {
    "balanced",
    "direct",
}


def check_release_automation_rollout(value: str) -> ReleaseAutomationRollout:
    if value in RELEASE_AUTOMATION_ROLLOUT_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_AUTOMATION_ROLLOUT_VALUES!r}")
