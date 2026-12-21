from typing import Literal

CustomerHealthReasonCode = Literal[
    "errors_worse", "invoice_overdue", "limits_hit", "open_issues", "suspended", "trial_ending", "usage_down"
]

CUSTOMER_HEALTH_REASON_CODE_VALUES: set[CustomerHealthReasonCode] = {
    "errors_worse",
    "invoice_overdue",
    "limits_hit",
    "open_issues",
    "suspended",
    "trial_ending",
    "usage_down",
}


def check_customer_health_reason_code(value: str) -> CustomerHealthReasonCode:
    if value in CUSTOMER_HEALTH_REASON_CODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CUSTOMER_HEALTH_REASON_CODE_VALUES!r}")
