from typing import Literal

PreviewRequestEvidenceMethod = Literal["DELETE", "GET", "HEAD", "OPTIONS", "OTHER", "PATCH", "POST", "PUT"]

PREVIEW_REQUEST_EVIDENCE_METHOD_VALUES: set[PreviewRequestEvidenceMethod] = {
    "DELETE",
    "GET",
    "HEAD",
    "OPTIONS",
    "OTHER",
    "PATCH",
    "POST",
    "PUT",
}


def check_preview_request_evidence_method(value: str) -> PreviewRequestEvidenceMethod:
    if value in PREVIEW_REQUEST_EVIDENCE_METHOD_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PREVIEW_REQUEST_EVIDENCE_METHOD_VALUES!r}")
