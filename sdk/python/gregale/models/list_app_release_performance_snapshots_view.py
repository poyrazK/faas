from typing import Literal

ListAppReleasePerformanceSnapshotsView = Literal["rollout_stages"]

LIST_APP_RELEASE_PERFORMANCE_SNAPSHOTS_VIEW_VALUES: set[ListAppReleasePerformanceSnapshotsView] = {
    "rollout_stages",
}


def check_list_app_release_performance_snapshots_view(value: str) -> ListAppReleasePerformanceSnapshotsView:
    if value in LIST_APP_RELEASE_PERFORMANCE_SNAPSHOTS_VIEW_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {LIST_APP_RELEASE_PERFORMANCE_SNAPSHOTS_VIEW_VALUES!r}"
    )
