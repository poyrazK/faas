from typing import Literal

RetentionFollowUpProgressTargetVerdict = Literal["target_met", "target_missed", "unavailable"]

RETENTION_FOLLOW_UP_PROGRESS_TARGET_VERDICT_VALUES: set[RetentionFollowUpProgressTargetVerdict] = {
    "target_met",
    "target_missed",
    "unavailable",
}


def check_retention_follow_up_progress_target_verdict(value: str) -> RetentionFollowUpProgressTargetVerdict:
    if value in RETENTION_FOLLOW_UP_PROGRESS_TARGET_VERDICT_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RETENTION_FOLLOW_UP_PROGRESS_TARGET_VERDICT_VALUES!r}"
    )
