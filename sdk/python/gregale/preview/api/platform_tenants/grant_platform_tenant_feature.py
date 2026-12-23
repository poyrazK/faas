from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.grant_platform_tenant_feature_request import GrantPlatformTenantFeatureRequest
from ...models.platform_tenant_feature_grant_response import PlatformTenantFeatureGrantResponse
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    id: UUID,
    key: str,
    *,
    body: GrantPlatformTenantFeatureRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/account/platform-tenants/{id}/feature-grants/{key}".format(
            id=quote(str(id), safe=""),
            key=quote(str(key), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> PlatformTenantFeatureGrantResponse | Problem | None:
    if response.status_code == 200:
        response_200 = PlatformTenantFeatureGrantResponse.from_dict(response.json())

        return response_200

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 422:
        response_422 = Problem.from_dict(response.json())

        return response_422

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[PlatformTenantFeatureGrantResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    id: UUID,
    key: str,
    *,
    client: AuthenticatedClient | Client,
    body: GrantPlatformTenantFeatureRequest,
) -> Response[PlatformTenantFeatureGrantResponse | Problem]:
    """Give a tenant a feature outside its plan.

     Replaces an earlier grant of the same feature. The grant outlives plan
    changes and ends at `expires_at` when set.

    Args:
        id (UUID):
        key (str):
        body (GrantPlatformTenantFeatureRequest): A feature grant's optional end.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PlatformTenantFeatureGrantResponse | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        key=key,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    id: UUID,
    key: str,
    *,
    client: AuthenticatedClient | Client,
    body: GrantPlatformTenantFeatureRequest,
) -> PlatformTenantFeatureGrantResponse | Problem | None:
    """Give a tenant a feature outside its plan.

     Replaces an earlier grant of the same feature. The grant outlives plan
    changes and ends at `expires_at` when set.

    Args:
        id (UUID):
        key (str):
        body (GrantPlatformTenantFeatureRequest): A feature grant's optional end.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PlatformTenantFeatureGrantResponse | Problem
    """

    return sync_detailed(
        id=id,
        key=key,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    id: UUID,
    key: str,
    *,
    client: AuthenticatedClient | Client,
    body: GrantPlatformTenantFeatureRequest,
) -> Response[PlatformTenantFeatureGrantResponse | Problem]:
    """Give a tenant a feature outside its plan.

     Replaces an earlier grant of the same feature. The grant outlives plan
    changes and ends at `expires_at` when set.

    Args:
        id (UUID):
        key (str):
        body (GrantPlatformTenantFeatureRequest): A feature grant's optional end.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PlatformTenantFeatureGrantResponse | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        key=key,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: UUID,
    key: str,
    *,
    client: AuthenticatedClient | Client,
    body: GrantPlatformTenantFeatureRequest,
) -> PlatformTenantFeatureGrantResponse | Problem | None:
    """Give a tenant a feature outside its plan.

     Replaces an earlier grant of the same feature. The grant outlives plan
    changes and ends at `expires_at` when set.

    Args:
        id (UUID):
        key (str):
        body (GrantPlatformTenantFeatureRequest): A feature grant's optional end.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PlatformTenantFeatureGrantResponse | Problem
    """

    return (
        await asyncio_detailed(
            id=id,
            key=key,
            client=client,
            body=body,
        )
    ).parsed
