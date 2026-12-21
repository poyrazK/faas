from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.cache_refresh_group_recheck_result import CacheRefreshGroupRecheckResult
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    id: str,
    receipt_id: UUID,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/edge-rules/{id}/cache-refresh/{receipt_id}/recheck-all".format(
            slug=quote(str(slug), safe=""),
            id=quote(str(id), safe=""),
            receipt_id=quote(str(receipt_id), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> CacheRefreshGroupRecheckResult | Problem | None:
    if response.status_code == 200:
        response_200 = CacheRefreshGroupRecheckResult.from_dict(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 402:
        response_402 = Problem.from_dict(response.json())

        return response_402

    if response.status_code == 403:
        response_403 = Problem.from_dict(response.json())

        return response_403

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 409:
        response_409 = Problem.from_dict(response.json())

        return response_409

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
) -> Response[CacheRefreshGroupRecheckResult | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    id: str,
    receipt_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[CacheRefreshGroupRecheckResult | Problem]:
    """Recheck every route from a confirmed grouped publish.

     Inspects cache metadata against one serving-gateway roster and returns results or errors for each
    route. The check leaves the app parked and the cache untouched.

    Args:
        slug (str):
        id (str):
        receipt_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[CacheRefreshGroupRecheckResult | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        id=id,
        receipt_id=receipt_id,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    id: str,
    receipt_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> CacheRefreshGroupRecheckResult | Problem | None:
    """Recheck every route from a confirmed grouped publish.

     Inspects cache metadata against one serving-gateway roster and returns results or errors for each
    route. The check leaves the app parked and the cache untouched.

    Args:
        slug (str):
        id (str):
        receipt_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        CacheRefreshGroupRecheckResult | Problem
    """

    return sync_detailed(
        slug=slug,
        id=id,
        receipt_id=receipt_id,
        client=client,
    ).parsed


async def asyncio_detailed(
    slug: str,
    id: str,
    receipt_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[CacheRefreshGroupRecheckResult | Problem]:
    """Recheck every route from a confirmed grouped publish.

     Inspects cache metadata against one serving-gateway roster and returns results or errors for each
    route. The check leaves the app parked and the cache untouched.

    Args:
        slug (str):
        id (str):
        receipt_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[CacheRefreshGroupRecheckResult | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        id=id,
        receipt_id=receipt_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    id: str,
    receipt_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> CacheRefreshGroupRecheckResult | Problem | None:
    """Recheck every route from a confirmed grouped publish.

     Inspects cache metadata against one serving-gateway roster and returns results or errors for each
    route. The check leaves the app parked and the cache untouched.

    Args:
        slug (str):
        id (str):
        receipt_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        CacheRefreshGroupRecheckResult | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            id=id,
            receipt_id=receipt_id,
            client=client,
        )
    ).parsed
