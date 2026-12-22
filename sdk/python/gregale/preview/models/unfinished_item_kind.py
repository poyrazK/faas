from typing import Literal

UnfinishedItemKind = Literal[
    "agent_approval", "environment_promotion", "first_git_preview", "release", "release_approval", "scheduled_release"
]

UNFINISHED_ITEM_KIND_VALUES: set[UnfinishedItemKind] = {
    "agent_approval",
    "environment_promotion",
    "first_git_preview",
    "release",
    "release_approval",
    "scheduled_release",
}


def check_unfinished_item_kind(value: str) -> UnfinishedItemKind:
    if value in UNFINISHED_ITEM_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {UNFINISHED_ITEM_KIND_VALUES!r}")
