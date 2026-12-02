from typing import Literal

PlanWorkloadImageSource = Literal["local_upload"]

PLAN_WORKLOAD_IMAGE_SOURCE_VALUES: set[PlanWorkloadImageSource] = {
    "local_upload",
}


def check_plan_workload_image_source(value: str) -> PlanWorkloadImageSource:
    if value in PLAN_WORKLOAD_IMAGE_SOURCE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PLAN_WORKLOAD_IMAGE_SOURCE_VALUES!r}")
