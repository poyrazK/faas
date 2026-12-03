from typing import Literal

ProjectReleaseImpactWorkloadReleaseTaskStatus = Literal[
    "cancelled",
    "failed",
    "not_configured",
    "not_run",
    "pending",
    "queued",
    "restoring",
    "running",
    "succeeded",
    "timed_out",
    "unavailable",
]

PROJECT_RELEASE_IMPACT_WORKLOAD_RELEASE_TASK_STATUS_VALUES: set[
    ProjectReleaseImpactWorkloadReleaseTaskStatus
] = {
    "cancelled",
    "failed",
    "not_configured",
    "not_run",
    "pending",
    "queued",
    "restoring",
    "running",
    "succeeded",
    "timed_out",
    "unavailable",
}


def check_project_release_impact_workload_release_task_status(
    value: str,
) -> ProjectReleaseImpactWorkloadReleaseTaskStatus:
    if value in PROJECT_RELEASE_IMPACT_WORKLOAD_RELEASE_TASK_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_IMPACT_WORKLOAD_RELEASE_TASK_STATUS_VALUES!r}"
    )
