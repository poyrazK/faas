from typing import Literal

RouteRegressionPathSamplePath = Literal["fresh_boot", "snapshot_restore", "unknown", "warm"]

ROUTE_REGRESSION_PATH_SAMPLE_PATH_VALUES: set[RouteRegressionPathSamplePath] = {
    "fresh_boot",
    "snapshot_restore",
    "unknown",
    "warm",
}


def check_route_regression_path_sample_path(
    value: str,
) -> RouteRegressionPathSamplePath:
    if value in ROUTE_REGRESSION_PATH_SAMPLE_PATH_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ROUTE_REGRESSION_PATH_SAMPLE_PATH_VALUES!r}")
