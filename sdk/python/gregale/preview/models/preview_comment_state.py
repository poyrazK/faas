from typing import Literal

PreviewCommentState = Literal["open", "resolved"]

PREVIEW_COMMENT_STATE_VALUES: set[PreviewCommentState] = {
    "open",
    "resolved",
}


def check_preview_comment_state(value: str) -> PreviewCommentState:
    if value in PREVIEW_COMMENT_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PREVIEW_COMMENT_STATE_VALUES!r}")
