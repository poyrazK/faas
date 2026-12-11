from typing import Literal

PostgresPromotionCaptureDeliveryEvidenceStatus = Literal["confirmed", "no_retained_confirmation"]

POSTGRES_PROMOTION_CAPTURE_DELIVERY_EVIDENCE_STATUS_VALUES: set[PostgresPromotionCaptureDeliveryEvidenceStatus] = {
    "confirmed",
    "no_retained_confirmation",
}


def check_postgres_promotion_capture_delivery_evidence_status(
    value: str,
) -> PostgresPromotionCaptureDeliveryEvidenceStatus:
    if value in POSTGRES_PROMOTION_CAPTURE_DELIVERY_EVIDENCE_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {POSTGRES_PROMOTION_CAPTURE_DELIVERY_EVIDENCE_STATUS_VALUES!r}"
    )
