from typing import Literal

DeploymentResponseCheckRequestMethod = Literal["GET", "HEAD"]

DEPLOYMENT_RESPONSE_CHECK_REQUEST_METHOD_VALUES: set[DeploymentResponseCheckRequestMethod] = {
    "GET",
    "HEAD",
}


def check_deployment_response_check_request_method(value: str) -> DeploymentResponseCheckRequestMethod:
    if value in DEPLOYMENT_RESPONSE_CHECK_REQUEST_METHOD_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DEPLOYMENT_RESPONSE_CHECK_REQUEST_METHOD_VALUES!r}")
