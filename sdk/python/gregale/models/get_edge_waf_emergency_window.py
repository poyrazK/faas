from typing import Literal

GetEdgeWAFEmergencyWindow = Literal["1h", "24h", "7d"]

GET_EDGE_WAF_EMERGENCY_WINDOW_VALUES: set[GetEdgeWAFEmergencyWindow] = {
    "1h",
    "24h",
    "7d",
}


def check_get_edge_waf_emergency_window(value: str) -> GetEdgeWAFEmergencyWindow:
    if value in GET_EDGE_WAF_EMERGENCY_WINDOW_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GET_EDGE_WAF_EMERGENCY_WINDOW_VALUES!r}")
