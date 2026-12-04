from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.cache_deploy_plan import CacheDeployPlan
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    *,
    body: CacheDeployPlan,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/apps/{slug}/cache-refresh-plan".format(
            slug=quote(str(slug), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> CacheDeployPlan | Problem | None:
    if response.status_code == 200:
        response_200 = CacheDeployPlan.from_dict(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 403:
        response_403 = Problem.from_dict(response.json())

        return response_403

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 422:
        response_422 = Problem.from_dict(response.json())

        return response_422

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[CacheDeployPlan | Problem]:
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
    body: CacheDeployPlan,
) -> Response[CacheDeployPlan | Problem]:
    """Save or disable automatic cache refresh after a production cutover.

     Saves one group for future full production cutovers. A refresh uses the promoted deployment and only
    wakes it if allow_wake is enabled.

    Args:
        slug (str):
        body (CacheDeployPlan): The public routes and wake policy for automatic cache refresh
            after a production cutover.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[CacheDeployPlan | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: CacheDeployPlan,
) -> CacheDeployPlan | Problem | None:
    """Save or disable automatic cache refresh after a production cutover.

     Saves one group for future full production cutovers. A refresh uses the promoted deployment and only
    wakes it if allow_wake is enabled.

    Args:
        slug (str):
        body (CacheDeployPlan): The public routes and wake policy for automatic cache refresh
            after a production cutover.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        CacheDeployPlan | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: CacheDeployPlan,
) -> Response[CacheDeployPlan | Problem]:
    """Save or disable automatic cache refresh after a production cutover.

     Saves one group for future full production cutovers. A refresh uses the promoted deployment and only
    wakes it if allow_wake is enabled.

    Args:
        slug (str):
        body (CacheDeployPlan): The public routes and wake policy for automatic cache refresh
            after a production cutover.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[CacheDeployPlan | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: CacheDeployPlan,
) -> CacheDeployPlan | Problem | None:
    """Save or disable automatic cache refresh after a production cutover.

     Saves one group for future full production cutovers. A refresh uses the promoted deployment and only
    wakes it if allow_wake is enabled.

    Args:
        slug (str):
        body (CacheDeployPlan): The public routes and wake policy for automatic cache refresh
            after a production cutover.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        CacheDeployPlan | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            body=body,
        )
    ).parsed
