from typing import Literal

CacheCheckRequestMethod = Literal["GET", "HEAD"]

CACHE_CHECK_REQUEST_METHOD_VALUES: set[CacheCheckRequestMethod] = {
    "GET",
    "HEAD",
}


def check_cache_check_request_method(value: str) -> CacheCheckRequestMethod:
    if value in CACHE_CHECK_REQUEST_METHOD_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CACHE_CHECK_REQUEST_METHOD_VALUES!r}")
