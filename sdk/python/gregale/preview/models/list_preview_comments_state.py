from typing import Literal

ListPreviewCommentsState = Literal["open", "resolved"]

LIST_PREVIEW_COMMENTS_STATE_VALUES: set[ListPreviewCommentsState] = {
    "open",
    "resolved",
}


def check_list_preview_comments_state(value: str) -> ListPreviewCommentsState:
    if value in LIST_PREVIEW_COMMENTS_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {LIST_PREVIEW_COMMENTS_STATE_VALUES!r}")
