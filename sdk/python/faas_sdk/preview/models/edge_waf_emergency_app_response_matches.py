from typing import Literal

EdgeWAFEmergencyAppResponseMatches = Literal["not_configured", "observed", "unavailable"]

EDGE_WAF_EMERGENCY_APP_RESPONSE_MATCHES_VALUES: set[EdgeWAFEmergencyAppResponseMatches] = {
    "not_configured",
    "observed",
    "unavailable",
}


def check_edge_waf_emergency_app_response_matches(value: str) -> EdgeWAFEmergencyAppResponseMatches:
    if value in EDGE_WAF_EMERGENCY_APP_RESPONSE_MATCHES_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {EDGE_WAF_EMERGENCY_APP_RESPONSE_MATCHES_VALUES!r}")
