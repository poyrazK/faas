from typing import Literal

PreviewInspectionResultMethod = Literal["GET", "HEAD"]

PREVIEW_INSPECTION_RESULT_METHOD_VALUES: set[PreviewInspectionResultMethod] = {
    "GET",
    "HEAD",
}


def check_preview_inspection_result_method(value: str) -> PreviewInspectionResultMethod:
    if value in PREVIEW_INSPECTION_RESULT_METHOD_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PREVIEW_INSPECTION_RESULT_METHOD_VALUES!r}")
