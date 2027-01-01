from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.bind_redis_cache_request import BindRedisCacheRequest
from ...models.problem import Problem
from ...models.redis_cache_binding import RedisCacheBinding
from ...types import Response


def _get_kwargs(
    name: str,
    *,
    body: BindRedisCacheRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/redis/{name}/bindings".format(
            name=quote(str(name), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | RedisCacheBinding | None:
    if response.status_code == 200:
        response_200 = RedisCacheBinding.from_dict(response.json())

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
) -> Response[Problem | RedisCacheBinding]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    name: str,
    *,
    client: AuthenticatedClient | Client,
    body: BindRedisCacheRequest,
) -> Response[Problem | RedisCacheBinding]:
    """Let an app use a Redis cache.

     Requires secrets write scope and a verified email address. Sets the cache URL in the app
    environment.

    Args:
        name (str):
        body (BindRedisCacheRequest): The app that can use the cache, and the environment variable
            to set.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RedisCacheBinding]
    """

    kwargs = _get_kwargs(
        name=name,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    name: str,
    *,
    client: AuthenticatedClient | Client,
    body: BindRedisCacheRequest,
) -> Problem | RedisCacheBinding | None:
    """Let an app use a Redis cache.

     Requires secrets write scope and a verified email address. Sets the cache URL in the app
    environment.

    Args:
        name (str):
        body (BindRedisCacheRequest): The app that can use the cache, and the environment variable
            to set.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | RedisCacheBinding
    """

    return sync_detailed(
        name=name,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    name: str,
    *,
    client: AuthenticatedClient | Client,
    body: BindRedisCacheRequest,
) -> Response[Problem | RedisCacheBinding]:
    """Let an app use a Redis cache.

     Requires secrets write scope and a verified email address. Sets the cache URL in the app
    environment.

    Args:
        name (str):
        body (BindRedisCacheRequest): The app that can use the cache, and the environment variable
            to set.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RedisCacheBinding]
    """

    kwargs = _get_kwargs(
        name=name,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    name: str,
    *,
    client: AuthenticatedClient | Client,
    body: BindRedisCacheRequest,
) -> Problem | RedisCacheBinding | None:
    """Let an app use a Redis cache.

     Requires secrets write scope and a verified email address. Sets the cache URL in the app
    environment.

    Args:
        name (str):
        body (BindRedisCacheRequest): The app that can use the cache, and the environment variable
            to set.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | RedisCacheBinding
    """

    return (
        await asyncio_detailed(
            name=name,
            client=client,
            body=body,
        )
    ).parsed
