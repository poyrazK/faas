from typing import Literal

UnfinishedItemKind = Literal["first_git_preview", "release"]

UNFINISHED_ITEM_KIND_VALUES: set[UnfinishedItemKind] = {
    "first_git_preview",
    "release",
}


def check_unfinished_item_kind(value: str) -> UnfinishedItemKind:
    if value in UNFINISHED_ITEM_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {UNFINISHED_ITEM_KIND_VALUES!r}")
