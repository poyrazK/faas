from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.cache_saved_check import CacheSavedCheck
from ...models.cache_saved_check_version_request import CacheSavedCheckVersionRequest
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    check_id: UUID,
    *,
    body: CacheSavedCheckVersionRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "patch",
        "url": "/v1/apps/{slug}/cache-saved-checks/{check_id}".format(
            slug=quote(str(slug), safe=""),
            check_id=quote(str(check_id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> CacheSavedCheck | Problem | None:
    if response.status_code == 200:
        response_200 = CacheSavedCheck.from_dict(response.json())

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

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[CacheSavedCheck | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    check_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: CacheSavedCheckVersionRequest,
) -> Response[CacheSavedCheck | Problem]:
    """Set the expected content version for a saved cache check.

    Args:
        slug (str):
        check_id (UUID):
        body (CacheSavedCheckVersionRequest): A replacement expected version for an existing cache
            check.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[CacheSavedCheck | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        check_id=check_id,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    check_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: CacheSavedCheckVersionRequest,
) -> CacheSavedCheck | Problem | None:
    """Set the expected content version for a saved cache check.

    Args:
        slug (str):
        check_id (UUID):
        body (CacheSavedCheckVersionRequest): A replacement expected version for an existing cache
            check.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        CacheSavedCheck | Problem
    """

    return sync_detailed(
        slug=slug,
        check_id=check_id,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    check_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: CacheSavedCheckVersionRequest,
) -> Response[CacheSavedCheck | Problem]:
    """Set the expected content version for a saved cache check.

    Args:
        slug (str):
        check_id (UUID):
        body (CacheSavedCheckVersionRequest): A replacement expected version for an existing cache
            check.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[CacheSavedCheck | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        check_id=check_id,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    check_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: CacheSavedCheckVersionRequest,
) -> CacheSavedCheck | Problem | None:
    """Set the expected content version for a saved cache check.

    Args:
        slug (str):
        check_id (UUID):
        body (CacheSavedCheckVersionRequest): A replacement expected version for an existing cache
            check.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        CacheSavedCheck | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            check_id=check_id,
            client=client,
            body=body,
        )
    ).parsed
