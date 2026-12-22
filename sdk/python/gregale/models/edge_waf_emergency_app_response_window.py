from typing import Literal

EdgeWAFEmergencyAppResponseWindow = Literal["1h", "24h", "7d"]

EDGE_WAF_EMERGENCY_APP_RESPONSE_WINDOW_VALUES: set[EdgeWAFEmergencyAppResponseWindow] = {
    "1h",
    "24h",
    "7d",
}


def check_edge_waf_emergency_app_response_window(value: str) -> EdgeWAFEmergencyAppResponseWindow:
    if value in EDGE_WAF_EMERGENCY_APP_RESPONSE_WINDOW_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {EDGE_WAF_EMERGENCY_APP_RESPONSE_WINDOW_VALUES!r}")
