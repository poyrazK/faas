from typing import Literal

UpdatePreviewCommentRequestState = Literal["open", "resolved"]

UPDATE_PREVIEW_COMMENT_REQUEST_STATE_VALUES: set[UpdatePreviewCommentRequestState] = {
    "open",
    "resolved",
}


def check_update_preview_comment_request_state(value: str) -> UpdatePreviewCommentRequestState:
    if value in UPDATE_PREVIEW_COMMENT_REQUEST_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {UPDATE_PREVIEW_COMMENT_REQUEST_STATE_VALUES!r}")
