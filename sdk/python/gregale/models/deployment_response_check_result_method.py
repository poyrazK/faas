from typing import Literal

DeploymentResponseCheckResultMethod = Literal["GET", "HEAD"]

DEPLOYMENT_RESPONSE_CHECK_RESULT_METHOD_VALUES: set[DeploymentResponseCheckResultMethod] = {
    "GET",
    "HEAD",
}


def check_deployment_response_check_result_method(value: str) -> DeploymentResponseCheckResultMethod:
    if value in DEPLOYMENT_RESPONSE_CHECK_RESULT_METHOD_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DEPLOYMENT_RESPONSE_CHECK_RESULT_METHOD_VALUES!r}")
