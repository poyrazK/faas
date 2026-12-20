from typing import Literal

PlatformTenantPlanAssignmentResponseSource = Literal["owner", "scheduled", "self_serve"]

PLATFORM_TENANT_PLAN_ASSIGNMENT_RESPONSE_SOURCE_VALUES: set[PlatformTenantPlanAssignmentResponseSource] = {
    "owner",
    "scheduled",
    "self_serve",
}


def check_platform_tenant_plan_assignment_response_source(value: str) -> PlatformTenantPlanAssignmentResponseSource:
    if value in PLATFORM_TENANT_PLAN_ASSIGNMENT_RESPONSE_SOURCE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PLATFORM_TENANT_PLAN_ASSIGNMENT_RESPONSE_SOURCE_VALUES!r}"
    )
