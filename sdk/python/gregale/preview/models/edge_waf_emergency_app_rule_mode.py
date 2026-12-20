from typing import Literal

EdgeWAFEmergencyAppRuleMode = Literal["block", "observe"]

EDGE_WAF_EMERGENCY_APP_RULE_MODE_VALUES: set[EdgeWAFEmergencyAppRuleMode] = {
    "block",
    "observe",
}


def check_edge_waf_emergency_app_rule_mode(value: str) -> EdgeWAFEmergencyAppRuleMode:
    if value in EDGE_WAF_EMERGENCY_APP_RULE_MODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {EDGE_WAF_EMERGENCY_APP_RULE_MODE_VALUES!r}")
