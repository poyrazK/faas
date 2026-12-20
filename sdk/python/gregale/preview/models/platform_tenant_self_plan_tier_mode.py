from typing import Literal

PlatformTenantSelfPlanTierMode = Literal["graduated", "volume"]

PLATFORM_TENANT_SELF_PLAN_TIER_MODE_VALUES: set[PlatformTenantSelfPlanTierMode] = {
    "graduated",
    "volume",
}


def check_platform_tenant_self_plan_tier_mode(value: str) -> PlatformTenantSelfPlanTierMode:
    if value in PLATFORM_TENANT_SELF_PLAN_TIER_MODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PLATFORM_TENANT_SELF_PLAN_TIER_MODE_VALUES!r}")
