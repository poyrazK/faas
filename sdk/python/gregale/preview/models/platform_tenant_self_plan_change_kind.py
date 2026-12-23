from typing import Literal

PlatformTenantSelfPlanChangeKind = Literal["cancel", "downgrade", "upgrade"]

PLATFORM_TENANT_SELF_PLAN_CHANGE_KIND_VALUES: set[PlatformTenantSelfPlanChangeKind] = {
    "cancel",
    "downgrade",
    "upgrade",
}


def check_platform_tenant_self_plan_change_kind(value: str) -> PlatformTenantSelfPlanChangeKind:
    if value in PLATFORM_TENANT_SELF_PLAN_CHANGE_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PLATFORM_TENANT_SELF_PLAN_CHANGE_KIND_VALUES!r}")
