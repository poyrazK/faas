from typing import Literal

SandboxUsageSummaryResponseBillingMode = Literal["live", "off", "shadow"]

SANDBOX_USAGE_SUMMARY_RESPONSE_BILLING_MODE_VALUES: set[SandboxUsageSummaryResponseBillingMode] = {
    "live",
    "off",
    "shadow",
}


def check_sandbox_usage_summary_response_billing_mode(value: str) -> SandboxUsageSummaryResponseBillingMode:
    if value in SANDBOX_USAGE_SUMMARY_RESPONSE_BILLING_MODE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {SANDBOX_USAGE_SUMMARY_RESPONSE_BILLING_MODE_VALUES!r}"
    )
