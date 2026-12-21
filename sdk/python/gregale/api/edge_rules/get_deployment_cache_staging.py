from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.cache_staging_progress import CacheStagingProgress
from ...models.problem import Problem
from ...types import UNSET, Response


def _get_kwargs(
    slug: str,
    deployment: UUID,
    *,
    attempt_id: UUID,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    json_attempt_id = str(attempt_id)
    params["attempt_id"] = json_attempt_id

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/deployments/{deployment}/cache-preflight/edge-readiness".format(
            slug=quote(str(slug), safe=""),
            deployment=quote(str(deployment), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> CacheStagingProgress | Problem | None:
    if response.status_code == 200:
        response_200 = CacheStagingProgress.from_dict(response.json())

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
) -> Response[CacheStagingProgress | Problem]:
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
    attempt_id: UUID,
) -> Response[CacheStagingProgress | Problem]:
    """See how many serving gateways have staged a prepared promotion.

    Args:
        slug (str):
        deployment (UUID):
        attempt_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[CacheStagingProgress | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        deployment=deployment,
        attempt_id=attempt_id,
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
    attempt_id: UUID,
) -> CacheStagingProgress | Problem | None:
    """See how many serving gateways have staged a prepared promotion.

    Args:
        slug (str):
        deployment (UUID):
        attempt_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        CacheStagingProgress | Problem
    """

    return sync_detailed(
        slug=slug,
        deployment=deployment,
        client=client,
        attempt_id=attempt_id,
    ).parsed


async def asyncio_detailed(
    slug: str,
    deployment: UUID,
    *,
    client: AuthenticatedClient | Client,
    attempt_id: UUID,
) -> Response[CacheStagingProgress | Problem]:
    """See how many serving gateways have staged a prepared promotion.

    Args:
        slug (str):
        deployment (UUID):
        attempt_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[CacheStagingProgress | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        deployment=deployment,
        attempt_id=attempt_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    deployment: UUID,
    *,
    client: AuthenticatedClient | Client,
    attempt_id: UUID,
) -> CacheStagingProgress | Problem | None:
    """See how many serving gateways have staged a prepared promotion.

    Args:
        slug (str):
        deployment (UUID):
        attempt_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        CacheStagingProgress | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            deployment=deployment,
            client=client,
            attempt_id=attempt_id,
        )
    ).parsed
