from typing import Literal

ReleasePreviewReadiness = Literal["failed", "pending", "ready", "superseded"]

RELEASE_PREVIEW_READINESS_VALUES: set[ReleasePreviewReadiness] = {
    "failed",
    "pending",
    "ready",
    "superseded",
}


def check_release_preview_readiness(value: str) -> ReleasePreviewReadiness:
    if value in RELEASE_PREVIEW_READINESS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_PREVIEW_READINESS_VALUES!r}")
