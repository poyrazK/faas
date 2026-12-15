from typing import Literal

ReleaseDiffPostgresChangeChange = Literal["added", "changed", "removed", "unchanged", "unknown"]

RELEASE_DIFF_POSTGRES_CHANGE_CHANGE_VALUES: set[ReleaseDiffPostgresChangeChange] = {
    "added",
    "changed",
    "removed",
    "unchanged",
    "unknown",
}


def check_release_diff_postgres_change_change(value: str) -> ReleaseDiffPostgresChangeChange:
    if value in RELEASE_DIFF_POSTGRES_CHANGE_CHANGE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_DIFF_POSTGRES_CHANGE_CHANGE_VALUES!r}")
