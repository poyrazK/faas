from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.cache_check_request import CacheCheckRequest
from ...models.cache_check_result import CacheCheckResult
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    id: str,
    *,
    body: CacheCheckRequest,
    idempotency_key: str | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}
    if not isinstance(idempotency_key, Unset):
        headers["Idempotency-Key"] = idempotency_key

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/edge-rules/{id}/cache-check".format(
            slug=quote(str(slug), safe=""),
            id=quote(str(id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> CacheCheckResult | Problem | None:
    if response.status_code == 200:
        response_200 = CacheCheckResult.from_dict(response.json())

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

    if response.status_code == 422:
        response_422 = Problem.from_dict(response.json())

        return response_422

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if response.status_code == 502:
        response_502 = Problem.from_dict(response.json())

        return response_502

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[CacheCheckResult | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: CacheCheckRequest,
    idempotency_key: str | Unset = UNSET,
) -> Response[CacheCheckResult | Problem]:
    """Test the live response cache for an enabled rule.

     Sends one anonymous GET or HEAD through Gregale's gateway. A miss
    can reach or wake the app. The response includes only the upstream
    HTTP status and the cache decision for the selected rule when
    confirmed. Redirects are returned without following them.

    Args:
        slug (str):
        id (str):
        idempotency_key (str | Unset):
        body (CacheCheckRequest): The hostname, path, and method for a live check of an enabled
            cache rule.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[CacheCheckResult | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        id=id,
        body=body,
        idempotency_key=idempotency_key,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: CacheCheckRequest,
    idempotency_key: str | Unset = UNSET,
) -> CacheCheckResult | Problem | None:
    """Test the live response cache for an enabled rule.

     Sends one anonymous GET or HEAD through Gregale's gateway. A miss
    can reach or wake the app. The response includes only the upstream
    HTTP status and the cache decision for the selected rule when
    confirmed. Redirects are returned without following them.

    Args:
        slug (str):
        id (str):
        idempotency_key (str | Unset):
        body (CacheCheckRequest): The hostname, path, and method for a live check of an enabled
            cache rule.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        CacheCheckResult | Problem
    """

    return sync_detailed(
        slug=slug,
        id=id,
        client=client,
        body=body,
        idempotency_key=idempotency_key,
    ).parsed


async def asyncio_detailed(
    slug: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: CacheCheckRequest,
    idempotency_key: str | Unset = UNSET,
) -> Response[CacheCheckResult | Problem]:
    """Test the live response cache for an enabled rule.

     Sends one anonymous GET or HEAD through Gregale's gateway. A miss
    can reach or wake the app. The response includes only the upstream
    HTTP status and the cache decision for the selected rule when
    confirmed. Redirects are returned without following them.

    Args:
        slug (str):
        id (str):
        idempotency_key (str | Unset):
        body (CacheCheckRequest): The hostname, path, and method for a live check of an enabled
            cache rule.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[CacheCheckResult | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        id=id,
        body=body,
        idempotency_key=idempotency_key,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: CacheCheckRequest,
    idempotency_key: str | Unset = UNSET,
) -> CacheCheckResult | Problem | None:
    """Test the live response cache for an enabled rule.

     Sends one anonymous GET or HEAD through Gregale's gateway. A miss
    can reach or wake the app. The response includes only the upstream
    HTTP status and the cache decision for the selected rule when
    confirmed. Redirects are returned without following them.

    Args:
        slug (str):
        id (str):
        idempotency_key (str | Unset):
        body (CacheCheckRequest): The hostname, path, and method for a live check of an enabled
            cache rule.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        CacheCheckResult | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            id=id,
            client=client,
            body=body,
            idempotency_key=idempotency_key,
        )
    ).parsed
