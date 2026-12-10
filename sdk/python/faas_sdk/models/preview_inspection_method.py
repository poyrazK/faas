from typing import Literal

PreviewInspectionMethod = Literal["GET", "HEAD"]

PREVIEW_INSPECTION_METHOD_VALUES: set[PreviewInspectionMethod] = {
    "GET",
    "HEAD",
}


def check_preview_inspection_method(value: str) -> PreviewInspectionMethod:
    if value in PREVIEW_INSPECTION_METHOD_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PREVIEW_INSPECTION_METHOD_VALUES!r}")
