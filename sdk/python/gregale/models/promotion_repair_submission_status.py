from typing import Literal

PromotionRepairSubmissionStatus = Literal["draft_registered", "publication_pending", "review"]

PROMOTION_REPAIR_SUBMISSION_STATUS_VALUES: set[PromotionRepairSubmissionStatus] = {
    "draft_registered",
    "publication_pending",
    "review",
}


def check_promotion_repair_submission_status(value: str) -> PromotionRepairSubmissionStatus:
    if value in PROMOTION_REPAIR_SUBMISSION_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PROMOTION_REPAIR_SUBMISSION_STATUS_VALUES!r}")
