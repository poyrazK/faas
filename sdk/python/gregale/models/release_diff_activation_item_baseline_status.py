from typing import Literal

ReleaseDiffActivationItemBaselineStatus = Literal["available", "none", "split", "unavailable"]

RELEASE_DIFF_ACTIVATION_ITEM_BASELINE_STATUS_VALUES: set[ReleaseDiffActivationItemBaselineStatus] = {
    "available",
    "none",
    "split",
    "unavailable",
}


def check_release_diff_activation_item_baseline_status(value: str) -> ReleaseDiffActivationItemBaselineStatus:
    if value in RELEASE_DIFF_ACTIVATION_ITEM_BASELINE_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_DIFF_ACTIVATION_ITEM_BASELINE_STATUS_VALUES!r}"
    )
