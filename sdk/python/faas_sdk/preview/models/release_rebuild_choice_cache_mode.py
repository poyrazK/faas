from typing import Literal

ReleaseRebuildChoiceCacheMode = Literal["bypass", "reuse"]

RELEASE_REBUILD_CHOICE_CACHE_MODE_VALUES: set[ReleaseRebuildChoiceCacheMode] = {
    "bypass",
    "reuse",
}


def check_release_rebuild_choice_cache_mode(value: str) -> ReleaseRebuildChoiceCacheMode:
    if value in RELEASE_REBUILD_CHOICE_CACHE_MODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_REBUILD_CHOICE_CACHE_MODE_VALUES!r}")
