from typing import Literal

StagedPreviewPromotionRollout = Literal["balanced"]

STAGED_PREVIEW_PROMOTION_ROLLOUT_VALUES: set[StagedPreviewPromotionRollout] = {
    "balanced",
}


def check_staged_preview_promotion_rollout(value: str) -> StagedPreviewPromotionRollout:
    if value in STAGED_PREVIEW_PROMOTION_ROLLOUT_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {STAGED_PREVIEW_PROMOTION_ROLLOUT_VALUES!r}")
