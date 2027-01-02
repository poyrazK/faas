from typing import Literal

ListDesktopRunsKind = Literal["browser", "desktop"]

LIST_DESKTOP_RUNS_KIND_VALUES: set[ListDesktopRunsKind] = {
    "browser",
    "desktop",
}


def check_list_desktop_runs_kind(value: str) -> ListDesktopRunsKind:
    if value in LIST_DESKTOP_RUNS_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {LIST_DESKTOP_RUNS_KIND_VALUES!r}")
