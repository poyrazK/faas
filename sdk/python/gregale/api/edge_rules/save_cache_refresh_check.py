from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.cache_refresh_save_check_request import CacheRefreshSaveCheckRequest
from ...models.cache_refresh_save_check_result import CacheRefreshSaveCheckResult
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    id: str,
    receipt_id: UUID,
    *,
    body: CacheRefreshSaveCheckRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/edge-rules/{id}/cache-refresh/{receipt_id}/save-check".format(
            slug=quote(str(slug), safe=""),
            id=quote(str(id), safe=""),
            receipt_id=quote(str(receipt_id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> CacheRefreshSaveCheckResult | Problem | None:
    if response.status_code == 200:
        response_200 = CacheRefreshSaveCheckResult.from_dict(response.json())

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
) -> Response[CacheRefreshSaveCheckResult | Problem]:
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
    body: CacheRefreshSaveCheckRequest,
) -> Response[CacheRefreshSaveCheckResult | Problem]:
    """Save one confirmed publish route as a cache check.

     Uses the receipt's hostname, route, rule, and verified version. A different saved version requires
    confirmation of the check ID and version returned by the previous attempt.

    Args:
        slug (str):
        id (str):
        receipt_id (UUID):
        body (CacheRefreshSaveCheckRequest): Selection and optional version confirmation for
            saving a published route.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[CacheRefreshSaveCheckResult | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        id=id,
        receipt_id=receipt_id,
        body=body,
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
    body: CacheRefreshSaveCheckRequest,
) -> CacheRefreshSaveCheckResult | Problem | None:
    """Save one confirmed publish route as a cache check.

     Uses the receipt's hostname, route, rule, and verified version. A different saved version requires
    confirmation of the check ID and version returned by the previous attempt.

    Args:
        slug (str):
        id (str):
        receipt_id (UUID):
        body (CacheRefreshSaveCheckRequest): Selection and optional version confirmation for
            saving a published route.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        CacheRefreshSaveCheckResult | Problem
    """

    return sync_detailed(
        slug=slug,
        id=id,
        receipt_id=receipt_id,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    id: str,
    receipt_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: CacheRefreshSaveCheckRequest,
) -> Response[CacheRefreshSaveCheckResult | Problem]:
    """Save one confirmed publish route as a cache check.

     Uses the receipt's hostname, route, rule, and verified version. A different saved version requires
    confirmation of the check ID and version returned by the previous attempt.

    Args:
        slug (str):
        id (str):
        receipt_id (UUID):
        body (CacheRefreshSaveCheckRequest): Selection and optional version confirmation for
            saving a published route.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[CacheRefreshSaveCheckResult | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        id=id,
        receipt_id=receipt_id,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    id: str,
    receipt_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: CacheRefreshSaveCheckRequest,
) -> CacheRefreshSaveCheckResult | Problem | None:
    """Save one confirmed publish route as a cache check.

     Uses the receipt's hostname, route, rule, and verified version. A different saved version requires
    confirmation of the check ID and version returned by the previous attempt.

    Args:
        slug (str):
        id (str):
        receipt_id (UUID):
        body (CacheRefreshSaveCheckRequest): Selection and optional version confirmation for
            saving a published route.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        CacheRefreshSaveCheckResult | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            id=id,
            receipt_id=receipt_id,
            client=client,
            body=body,
        )
    ).parsed
