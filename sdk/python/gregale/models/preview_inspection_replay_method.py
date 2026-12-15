from typing import Literal

PreviewInspectionReplayMethod = Literal["GET", "HEAD"]

PREVIEW_INSPECTION_REPLAY_METHOD_VALUES: set[PreviewInspectionReplayMethod] = {
    "GET",
    "HEAD",
}


def check_preview_inspection_replay_method(value: str) -> PreviewInspectionReplayMethod:
    if value in PREVIEW_INSPECTION_REPLAY_METHOD_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PREVIEW_INSPECTION_REPLAY_METHOD_VALUES!r}")
