from typing import Literal

OIDCExchangeRequestCapability = Literal[
    "agent",
    "environment-preflight",
    "preview-browser-check",
    "preview-read",
    "preview-verify",
    "production-smoke",
    "staged-deployment-check",
]

OIDC_EXCHANGE_REQUEST_CAPABILITY_VALUES: set[OIDCExchangeRequestCapability] = {
    "agent",
    "environment-preflight",
    "preview-browser-check",
    "preview-read",
    "preview-verify",
    "production-smoke",
    "staged-deployment-check",
}


def check_oidc_exchange_request_capability(value: str) -> OIDCExchangeRequestCapability:
    if value in OIDC_EXCHANGE_REQUEST_CAPABILITY_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {OIDC_EXCHANGE_REQUEST_CAPABILITY_VALUES!r}")
