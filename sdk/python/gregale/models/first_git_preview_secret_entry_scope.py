from typing import Literal

FirstGitPreviewSecretEntryScope = Literal["default", "pr-preview"]

FIRST_GIT_PREVIEW_SECRET_ENTRY_SCOPE_VALUES: set[FirstGitPreviewSecretEntryScope] = {
    "default",
    "pr-preview",
}


def check_first_git_preview_secret_entry_scope(value: str) -> FirstGitPreviewSecretEntryScope:
    if value in FIRST_GIT_PREVIEW_SECRET_ENTRY_SCOPE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {FIRST_GIT_PREVIEW_SECRET_ENTRY_SCOPE_VALUES!r}")
