from typing import Literal

DeployTokenResponseScopesItem = Literal[
    "agent",
    "apps:read",
    "deploy:write",
    "env:write",
    "logs:read",
    "previews:request",
    "secrets:request",
    "storage:manage",
    "usage:read",
]

DEPLOY_TOKEN_RESPONSE_SCOPES_ITEM_VALUES: set[DeployTokenResponseScopesItem] = {
    "agent",
    "apps:read",
    "deploy:write",
    "env:write",
    "logs:read",
    "previews:request",
    "secrets:request",
    "storage:manage",
    "usage:read",
}


def check_deploy_token_response_scopes_item(value: str) -> DeployTokenResponseScopesItem:
    if value in DEPLOY_TOKEN_RESPONSE_SCOPES_ITEM_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DEPLOY_TOKEN_RESPONSE_SCOPES_ITEM_VALUES!r}")
