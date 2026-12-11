from typing import Literal

SetReleaseAutomationRequestRollout = Literal["balanced", "direct"]

SET_RELEASE_AUTOMATION_REQUEST_ROLLOUT_VALUES: set[SetReleaseAutomationRequestRollout] = {
    "balanced",
    "direct",
}


def check_set_release_automation_request_rollout(value: str) -> SetReleaseAutomationRequestRollout:
    if value in SET_RELEASE_AUTOMATION_REQUEST_ROLLOUT_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {SET_RELEASE_AUTOMATION_REQUEST_ROLLOUT_VALUES!r}")
