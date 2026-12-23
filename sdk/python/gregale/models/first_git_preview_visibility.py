from typing import Literal

FirstGitPreviewVisibility = Literal["internal", "public"]

FIRST_GIT_PREVIEW_VISIBILITY_VALUES: set[FirstGitPreviewVisibility] = {
    "internal",
    "public",
}


def check_first_git_preview_visibility(value: str) -> FirstGitPreviewVisibility:
    if value in FIRST_GIT_PREVIEW_VISIBILITY_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {FIRST_GIT_PREVIEW_VISIBILITY_VALUES!r}")
