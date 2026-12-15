from typing import Literal

PreviewConfigurationRetryResponseStatus = Literal["retry_requested"]

PREVIEW_CONFIGURATION_RETRY_RESPONSE_STATUS_VALUES: set[PreviewConfigurationRetryResponseStatus] = {
    "retry_requested",
}


def check_preview_configuration_retry_response_status(value: str) -> PreviewConfigurationRetryResponseStatus:
    if value in PREVIEW_CONFIGURATION_RETRY_RESPONSE_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PREVIEW_CONFIGURATION_RETRY_RESPONSE_STATUS_VALUES!r}"
    )
