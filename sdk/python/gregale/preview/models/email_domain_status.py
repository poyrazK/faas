from typing import Literal

EmailDomainStatus = Literal["disabled", "pending", "verified"]

EMAIL_DOMAIN_STATUS_VALUES: set[EmailDomainStatus] = {
    "disabled",
    "pending",
    "verified",
}


def check_email_domain_status(value: str) -> EmailDomainStatus:
    if value in EMAIL_DOMAIN_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {EMAIL_DOMAIN_STATUS_VALUES!r}")
