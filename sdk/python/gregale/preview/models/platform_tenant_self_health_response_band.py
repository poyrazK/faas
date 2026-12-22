from typing import Literal

PlatformTenantSelfHealthResponseBand = Literal["at_risk", "critical", "healthy", "unknown"]

PLATFORM_TENANT_SELF_HEALTH_RESPONSE_BAND_VALUES: set[PlatformTenantSelfHealthResponseBand] = {
    "at_risk",
    "critical",
    "healthy",
    "unknown",
}


def check_platform_tenant_self_health_response_band(value: str) -> PlatformTenantSelfHealthResponseBand:
    if value in PLATFORM_TENANT_SELF_HEALTH_RESPONSE_BAND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PLATFORM_TENANT_SELF_HEALTH_RESPONSE_BAND_VALUES!r}")
