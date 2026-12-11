from typing import Literal

CacheRefreshReceiptState = Literal["active", "failed", "publishing", "queued", "refreshing", "waiting_for_app"]

CACHE_REFRESH_RECEIPT_STATE_VALUES: set[CacheRefreshReceiptState] = {
    "active",
    "failed",
    "publishing",
    "queued",
    "refreshing",
    "waiting_for_app",
}


def check_cache_refresh_receipt_state(value: str) -> CacheRefreshReceiptState:
    if value in CACHE_REFRESH_RECEIPT_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CACHE_REFRESH_RECEIPT_STATE_VALUES!r}")
