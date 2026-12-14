from typing import Literal

PreviewFixTrackingResponsePublicationStatus = Literal[
    "published", "queued", "retry_available", "superseded", "verification_unavailable", "waiting_for_verification"
]

PREVIEW_FIX_TRACKING_RESPONSE_PUBLICATION_STATUS_VALUES: set[PreviewFixTrackingResponsePublicationStatus] = {
    "published",
    "queued",
    "retry_available",
    "superseded",
    "verification_unavailable",
    "waiting_for_verification",
}


def check_preview_fix_tracking_response_publication_status(value: str) -> PreviewFixTrackingResponsePublicationStatus:
    if value in PREVIEW_FIX_TRACKING_RESPONSE_PUBLICATION_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PREVIEW_FIX_TRACKING_RESPONSE_PUBLICATION_STATUS_VALUES!r}"
    )
