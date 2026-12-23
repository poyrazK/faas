from typing import Literal

PlatformTenantFeatureAccessSource = Literal["grant", "plan", "unrestricted"]

PLATFORM_TENANT_FEATURE_ACCESS_SOURCE_VALUES: set[PlatformTenantFeatureAccessSource] = {
    "grant",
    "plan",
    "unrestricted",
}


def check_platform_tenant_feature_access_source(value: str) -> PlatformTenantFeatureAccessSource:
    if value in PLATFORM_TENANT_FEATURE_ACCESS_SOURCE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PLATFORM_TENANT_FEATURE_ACCESS_SOURCE_VALUES!r}")
