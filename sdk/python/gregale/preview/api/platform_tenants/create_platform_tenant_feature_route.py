from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.create_platform_tenant_feature_route_request import CreatePlatformTenantFeatureRouteRequest
from ...models.create_platform_tenant_feature_route_response import CreatePlatformTenantFeatureRouteResponse
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    body: CreatePlatformTenantFeatureRouteRequest,
    idempotency_key: str | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}
    if not isinstance(idempotency_key, Unset):
        headers["Idempotency-Key"] = idempotency_key

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/tenant-feature-routes".format(
            slug=quote(str(slug), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> CreatePlatformTenantFeatureRouteResponse | Problem | None:
    if response.status_code == 201:
        response_201 = CreatePlatformTenantFeatureRouteResponse.from_dict(response.json())

        return response_201

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 409:
        response_409 = Problem.from_dict(response.json())

        return response_409

    if response.status_code == 422:
        response_422 = Problem.from_dict(response.json())

        return response_422

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[CreatePlatformTenantFeatureRouteResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: CreatePlatformTenantFeatureRouteRequest,
    idempotency_key: str | Unset = UNSET,
) -> Response[CreatePlatformTenantFeatureRouteResponse | Problem]:
    """Make the app's requests on a path need a plan feature.

     A request must satisfy every feature route that matches it. An app keeps at
    most 100. The response names the plans whose customers still pass, because
    they do not list features. A feature route is not authentication: it does not
    refuse a request without a verified customer.

    Args:
        slug (str):
        idempotency_key (str | Unset):
        body (CreatePlatformTenantFeatureRouteRequest): The requests that need a feature.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[CreatePlatformTenantFeatureRouteResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        body=body,
        idempotency_key=idempotency_key,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: CreatePlatformTenantFeatureRouteRequest,
    idempotency_key: str | Unset = UNSET,
) -> CreatePlatformTenantFeatureRouteResponse | Problem | None:
    """Make the app's requests on a path need a plan feature.

     A request must satisfy every feature route that matches it. An app keeps at
    most 100. The response names the plans whose customers still pass, because
    they do not list features. A feature route is not authentication: it does not
    refuse a request without a verified customer.

    Args:
        slug (str):
        idempotency_key (str | Unset):
        body (CreatePlatformTenantFeatureRouteRequest): The requests that need a feature.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        CreatePlatformTenantFeatureRouteResponse | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        body=body,
        idempotency_key=idempotency_key,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: CreatePlatformTenantFeatureRouteRequest,
    idempotency_key: str | Unset = UNSET,
) -> Response[CreatePlatformTenantFeatureRouteResponse | Problem]:
    """Make the app's requests on a path need a plan feature.

     A request must satisfy every feature route that matches it. An app keeps at
    most 100. The response names the plans whose customers still pass, because
    they do not list features. A feature route is not authentication: it does not
    refuse a request without a verified customer.

    Args:
        slug (str):
        idempotency_key (str | Unset):
        body (CreatePlatformTenantFeatureRouteRequest): The requests that need a feature.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[CreatePlatformTenantFeatureRouteResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        body=body,
        idempotency_key=idempotency_key,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: CreatePlatformTenantFeatureRouteRequest,
    idempotency_key: str | Unset = UNSET,
) -> CreatePlatformTenantFeatureRouteResponse | Problem | None:
    """Make the app's requests on a path need a plan feature.

     A request must satisfy every feature route that matches it. An app keeps at
    most 100. The response names the plans whose customers still pass, because
    they do not list features. A feature route is not authentication: it does not
    refuse a request without a verified customer.

    Args:
        slug (str):
        idempotency_key (str | Unset):
        body (CreatePlatformTenantFeatureRouteRequest): The requests that need a feature.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        CreatePlatformTenantFeatureRouteResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            body=body,
            idempotency_key=idempotency_key,
        )
    ).parsed
