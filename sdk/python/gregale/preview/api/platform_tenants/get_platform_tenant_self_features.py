from http import HTTPStatus
from typing import Any

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.platform_tenant_self_features_response import PlatformTenantSelfFeaturesResponse
from ...models.problem import Problem
from ...types import Response


def _get_kwargs() -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/platform-tenant-self/features",
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> PlatformTenantSelfFeaturesResponse | Problem | None:
    if response.status_code == 200:
        response_200 = PlatformTenantSelfFeaturesResponse.from_dict(response.json())

        return response_200

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 403:
        response_403 = Problem.from_dict(response.json())

        return response_403

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[PlatformTenantSelfFeaturesResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    *,
    client: AuthenticatedClient | Client,
) -> Response[PlatformTenantSelfFeaturesResponse | Problem]:
    """Read which features this tenant has now.

     Requires a tenant-bound access token with platform_tenant:plan:read.
    Lists the features the tenant has, and those that a plan it may pick
    would add with `allowed: false`. Other features of the provider are
    left out.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PlatformTenantSelfFeaturesResponse | Problem]
    """

    kwargs = _get_kwargs()

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    *,
    client: AuthenticatedClient | Client,
) -> PlatformTenantSelfFeaturesResponse | Problem | None:
    """Read which features this tenant has now.

     Requires a tenant-bound access token with platform_tenant:plan:read.
    Lists the features the tenant has, and those that a plan it may pick
    would add with `allowed: false`. Other features of the provider are
    left out.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PlatformTenantSelfFeaturesResponse | Problem
    """

    return sync_detailed(
        client=client,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient | Client,
) -> Response[PlatformTenantSelfFeaturesResponse | Problem]:
    """Read which features this tenant has now.

     Requires a tenant-bound access token with platform_tenant:plan:read.
    Lists the features the tenant has, and those that a plan it may pick
    would add with `allowed: false`. Other features of the provider are
    left out.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PlatformTenantSelfFeaturesResponse | Problem]
    """

    kwargs = _get_kwargs()

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    *,
    client: AuthenticatedClient | Client,
) -> PlatformTenantSelfFeaturesResponse | Problem | None:
    """Read which features this tenant has now.

     Requires a tenant-bound access token with platform_tenant:plan:read.
    Lists the features the tenant has, and those that a plan it may pick
    would add with `allowed: false`. Other features of the provider are
    left out.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PlatformTenantSelfFeaturesResponse | Problem
    """

    return (
        await asyncio_detailed(
            client=client,
        )
    ).parsed
