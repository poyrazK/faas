from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.redis_cache_unbinding import RedisCacheUnbinding
from ...types import UNSET, Response, Unset


def _get_kwargs(
    name: str,
    app: str,
    *,
    unset_env: bool | Unset = False,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["unset_env"] = unset_env

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "delete",
        "url": "/v1/redis/{name}/bindings/{app}".format(
            name=quote(str(name), safe=""),
            app=quote(str(app), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | RedisCacheUnbinding | None:
    if response.status_code == 200:
        response_200 = RedisCacheUnbinding.from_dict(response.json())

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

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | RedisCacheUnbinding]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    name: str,
    app: str,
    *,
    client: AuthenticatedClient | Client,
    unset_env: bool | Unset = False,
) -> Response[Problem | RedisCacheUnbinding]:
    """Remove an app from a Redis cache.

     Requires secrets write scope. The environment variable stays unless unset_env is true.

    Args:
        name (str):
        app (str):
        unset_env (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RedisCacheUnbinding]
    """

    kwargs = _get_kwargs(
        name=name,
        app=app,
        unset_env=unset_env,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    name: str,
    app: str,
    *,
    client: AuthenticatedClient | Client,
    unset_env: bool | Unset = False,
) -> Problem | RedisCacheUnbinding | None:
    """Remove an app from a Redis cache.

     Requires secrets write scope. The environment variable stays unless unset_env is true.

    Args:
        name (str):
        app (str):
        unset_env (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | RedisCacheUnbinding
    """

    return sync_detailed(
        name=name,
        app=app,
        client=client,
        unset_env=unset_env,
    ).parsed


async def asyncio_detailed(
    name: str,
    app: str,
    *,
    client: AuthenticatedClient | Client,
    unset_env: bool | Unset = False,
) -> Response[Problem | RedisCacheUnbinding]:
    """Remove an app from a Redis cache.

     Requires secrets write scope. The environment variable stays unless unset_env is true.

    Args:
        name (str):
        app (str):
        unset_env (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RedisCacheUnbinding]
    """

    kwargs = _get_kwargs(
        name=name,
        app=app,
        unset_env=unset_env,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    name: str,
    app: str,
    *,
    client: AuthenticatedClient | Client,
    unset_env: bool | Unset = False,
) -> Problem | RedisCacheUnbinding | None:
    """Remove an app from a Redis cache.

     Requires secrets write scope. The environment variable stays unless unset_env is true.

    Args:
        name (str):
        app (str):
        unset_env (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | RedisCacheUnbinding
    """

    return (
        await asyncio_detailed(
            name=name,
            app=app,
            client=client,
            unset_env=unset_env,
        )
    ).parsed
