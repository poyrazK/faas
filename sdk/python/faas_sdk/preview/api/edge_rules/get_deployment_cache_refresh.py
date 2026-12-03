from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.cache_refresh_receipt import CacheRefreshReceipt
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    deployment: UUID,
    *,
    receipt_id: UUID | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    json_receipt_id: str | Unset = UNSET
    if not isinstance(receipt_id, Unset):
        json_receipt_id = str(receipt_id)
    params["receipt_id"] = json_receipt_id

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/deployments/{deployment}/cache-refresh".format(
            slug=quote(str(slug), safe=""),
            deployment=quote(str(deployment), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> CacheRefreshReceipt | Problem | None:
    if response.status_code == 200:
        response_200 = CacheRefreshReceipt.from_dict(response.json())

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
) -> Response[CacheRefreshReceipt | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    deployment: UUID,
    *,
    client: AuthenticatedClient | Client,
    receipt_id: UUID | Unset = UNSET,
) -> Response[CacheRefreshReceipt | Problem]:
    """Read an automatic cache refresh receipt for this deployment.

    Args:
        slug (str):
        deployment (UUID):
        receipt_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[CacheRefreshReceipt | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        deployment=deployment,
        receipt_id=receipt_id,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    deployment: UUID,
    *,
    client: AuthenticatedClient | Client,
    receipt_id: UUID | Unset = UNSET,
) -> CacheRefreshReceipt | Problem | None:
    """Read an automatic cache refresh receipt for this deployment.

    Args:
        slug (str):
        deployment (UUID):
        receipt_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        CacheRefreshReceipt | Problem
    """

    return sync_detailed(
        slug=slug,
        deployment=deployment,
        client=client,
        receipt_id=receipt_id,
    ).parsed


async def asyncio_detailed(
    slug: str,
    deployment: UUID,
    *,
    client: AuthenticatedClient | Client,
    receipt_id: UUID | Unset = UNSET,
) -> Response[CacheRefreshReceipt | Problem]:
    """Read an automatic cache refresh receipt for this deployment.

    Args:
        slug (str):
        deployment (UUID):
        receipt_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[CacheRefreshReceipt | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        deployment=deployment,
        receipt_id=receipt_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    deployment: UUID,
    *,
    client: AuthenticatedClient | Client,
    receipt_id: UUID | Unset = UNSET,
) -> CacheRefreshReceipt | Problem | None:
    """Read an automatic cache refresh receipt for this deployment.

    Args:
        slug (str):
        deployment (UUID):
        receipt_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        CacheRefreshReceipt | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            deployment=deployment,
            client=client,
            receipt_id=receipt_id,
        )
    ).parsed
