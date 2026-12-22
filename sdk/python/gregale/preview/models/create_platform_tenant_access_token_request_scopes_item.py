from typing import Literal

CreatePlatformTenantAccessTokenRequestScopesItem = Literal[
    "platform_tenant:activation:read",
    "platform_tenant:consumers:manage",
    "platform_tenant:credentials:manage",
    "platform_tenant:credentials:read",
    "platform_tenant:events:manage",
    "platform_tenant:events:read",
    "platform_tenant:health:read",
    "platform_tenant:hostnames:manage",
    "platform_tenant:invocations:manage",
    "platform_tenant:invocations:read",
    "platform_tenant:plan:manage",
    "platform_tenant:plan:read",
    "platform_tenant:statements:read",
    "platform_tenant:stored_workflows:manage",
    "platform_tenant:stored_workflows:read",
    "platform_tenant:usage:read",
]

CREATE_PLATFORM_TENANT_ACCESS_TOKEN_REQUEST_SCOPES_ITEM_VALUES: set[
    CreatePlatformTenantAccessTokenRequestScopesItem
] = {
    "platform_tenant:activation:read",
    "platform_tenant:consumers:manage",
    "platform_tenant:credentials:manage",
    "platform_tenant:credentials:read",
    "platform_tenant:events:manage",
    "platform_tenant:events:read",
    "platform_tenant:health:read",
    "platform_tenant:hostnames:manage",
    "platform_tenant:invocations:manage",
    "platform_tenant:invocations:read",
    "platform_tenant:plan:manage",
    "platform_tenant:plan:read",
    "platform_tenant:statements:read",
    "platform_tenant:stored_workflows:manage",
    "platform_tenant:stored_workflows:read",
    "platform_tenant:usage:read",
}


def check_create_platform_tenant_access_token_request_scopes_item(
    value: str,
) -> CreatePlatformTenantAccessTokenRequestScopesItem:
    if value in CREATE_PLATFORM_TENANT_ACCESS_TOKEN_REQUEST_SCOPES_ITEM_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {CREATE_PLATFORM_TENANT_ACCESS_TOKEN_REQUEST_SCOPES_ITEM_VALUES!r}"
    )
