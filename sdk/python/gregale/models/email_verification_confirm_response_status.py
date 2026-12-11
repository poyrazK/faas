from typing import Literal

EmailVerificationConfirmResponseStatus = Literal["already_verified", "verified"]

EMAIL_VERIFICATION_CONFIRM_RESPONSE_STATUS_VALUES: set[EmailVerificationConfirmResponseStatus] = {
    "already_verified",
    "verified",
}


def check_email_verification_confirm_response_status(value: str) -> EmailVerificationConfirmResponseStatus:
    if value in EMAIL_VERIFICATION_CONFIRM_RESPONSE_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {EMAIL_VERIFICATION_CONFIRM_RESPONSE_STATUS_VALUES!r}"
    )
