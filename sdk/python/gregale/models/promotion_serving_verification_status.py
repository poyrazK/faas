from typing import Literal

PromotionServingVerificationStatus = Literal["failed", "pending", "superseded", "unavailable", "verified"]

PROMOTION_SERVING_VERIFICATION_STATUS_VALUES: set[PromotionServingVerificationStatus] = {
    "failed",
    "pending",
    "superseded",
    "unavailable",
    "verified",
}


def check_promotion_serving_verification_status(value: str) -> PromotionServingVerificationStatus:
    if value in PROMOTION_SERVING_VERIFICATION_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PROMOTION_SERVING_VERIFICATION_STATUS_VALUES!r}")
