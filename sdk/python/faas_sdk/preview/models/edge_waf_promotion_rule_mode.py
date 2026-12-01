from typing import Literal

EdgeWAFPromotionRuleMode = Literal["enforce", "log"]

EDGE_WAF_PROMOTION_RULE_MODE_VALUES: set[EdgeWAFPromotionRuleMode] = {
    "enforce",
    "log",
}


def check_edge_waf_promotion_rule_mode(value: str) -> EdgeWAFPromotionRuleMode:
    if value in EDGE_WAF_PROMOTION_RULE_MODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {EDGE_WAF_PROMOTION_RULE_MODE_VALUES!r}")
