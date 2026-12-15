from typing import Literal

RegressionIncidentKind = Literal["errors", "latency_and_errors"]

REGRESSION_INCIDENT_KIND_VALUES: set[RegressionIncidentKind] = {
    "errors",
    "latency_and_errors",
}


def check_regression_incident_kind(value: str) -> RegressionIncidentKind:
    if value in REGRESSION_INCIDENT_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {REGRESSION_INCIDENT_KIND_VALUES!r}")
