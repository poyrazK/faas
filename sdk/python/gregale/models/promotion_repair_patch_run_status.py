from typing import Literal

PromotionRepairPatchRunStatus = Literal["failed", "queued", "running", "verified"]

PROMOTION_REPAIR_PATCH_RUN_STATUS_VALUES: set[PromotionRepairPatchRunStatus] = {
    "failed",
    "queued",
    "running",
    "verified",
}


def check_promotion_repair_patch_run_status(value: str) -> PromotionRepairPatchRunStatus:
    if value in PROMOTION_REPAIR_PATCH_RUN_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PROMOTION_REPAIR_PATCH_RUN_STATUS_VALUES!r}")
