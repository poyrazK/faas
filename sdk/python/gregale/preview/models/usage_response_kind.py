from typing import Literal

UsageResponseKind = Literal["sandbox"]

USAGE_RESPONSE_KIND_VALUES: set[UsageResponseKind] = {
    "sandbox",
}


def check_usage_response_kind(value: str) -> UsageResponseKind:
    if value in USAGE_RESPONSE_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {USAGE_RESPONSE_KIND_VALUES!r}")
