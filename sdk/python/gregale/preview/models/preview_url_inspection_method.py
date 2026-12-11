from typing import Literal

PreviewURLInspectionMethod = Literal["GET", "HEAD"]

PREVIEW_URL_INSPECTION_METHOD_VALUES: set[PreviewURLInspectionMethod] = {
    "GET",
    "HEAD",
}


def check_preview_url_inspection_method(value: str) -> PreviewURLInspectionMethod:
    if value in PREVIEW_URL_INSPECTION_METHOD_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PREVIEW_URL_INSPECTION_METHOD_VALUES!r}")
