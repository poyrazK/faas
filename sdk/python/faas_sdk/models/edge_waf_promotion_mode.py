from typing import Literal

EdgeWAFPromotionMode = Literal["block", "observe", "warn"]

EDGE_WAF_PROMOTION_MODE_VALUES: set[EdgeWAFPromotionMode] = {
    "block",
    "observe",
    "warn",
}


def check_edge_waf_promotion_mode(value: str) -> EdgeWAFPromotionMode:
    if value in EDGE_WAF_PROMOTION_MODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {EDGE_WAF_PROMOTION_MODE_VALUES!r}")
