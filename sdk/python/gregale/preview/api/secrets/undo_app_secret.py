from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.config_rollback_response import ConfigRollbackResponse
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    key: str,
    *,
    guard: bool | Unset = UNSET,
    scope: str | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["guard"] = guard

    params["scope"] = scope

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/secrets/{key}/undo".format(
            slug=quote(str(slug), safe=""),
            key=quote(str(key), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> ConfigRollbackResponse | Problem | None:
    if response.status_code == 200:
        response_200 = ConfigRollbackResponse.from_dict(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 409:
        response_409 = Problem.from_dict(response.json())

        return response_409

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
) -> Response[ConfigRollbackResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    key: str,
    *,
    client: AuthenticatedClient | Client,
    guard: bool | Unset = UNSET,
    scope: str | Unset = UNSET,
) -> Response[ConfigRollbackResponse | Problem]:
    """Restore a sealed secret's previous value.

     Restores the newest retained earlier value of the key that differs
    from the current one, as a config rollback to the revision that
    recorded it. Earlier values are kept sealed for 30 days, at most 10
    per key; plaintext is never returned.

    Args:
        slug (str):
        key (str):
        guard (bool | Unset):
        scope (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ConfigRollbackResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        key=key,
        guard=guard,
        scope=scope,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    key: str,
    *,
    client: AuthenticatedClient | Client,
    guard: bool | Unset = UNSET,
    scope: str | Unset = UNSET,
) -> ConfigRollbackResponse | Problem | None:
    """Restore a sealed secret's previous value.

     Restores the newest retained earlier value of the key that differs
    from the current one, as a config rollback to the revision that
    recorded it. Earlier values are kept sealed for 30 days, at most 10
    per key; plaintext is never returned.

    Args:
        slug (str):
        key (str):
        guard (bool | Unset):
        scope (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ConfigRollbackResponse | Problem
    """

    return sync_detailed(
        slug=slug,
        key=key,
        client=client,
        guard=guard,
        scope=scope,
    ).parsed


async def asyncio_detailed(
    slug: str,
    key: str,
    *,
    client: AuthenticatedClient | Client,
    guard: bool | Unset = UNSET,
    scope: str | Unset = UNSET,
) -> Response[ConfigRollbackResponse | Problem]:
    """Restore a sealed secret's previous value.

     Restores the newest retained earlier value of the key that differs
    from the current one, as a config rollback to the revision that
    recorded it. Earlier values are kept sealed for 30 days, at most 10
    per key; plaintext is never returned.

    Args:
        slug (str):
        key (str):
        guard (bool | Unset):
        scope (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ConfigRollbackResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        key=key,
        guard=guard,
        scope=scope,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    key: str,
    *,
    client: AuthenticatedClient | Client,
    guard: bool | Unset = UNSET,
    scope: str | Unset = UNSET,
) -> ConfigRollbackResponse | Problem | None:
    """Restore a sealed secret's previous value.

     Restores the newest retained earlier value of the key that differs
    from the current one, as a config rollback to the revision that
    recorded it. Earlier values are kept sealed for 30 days, at most 10
    per key; plaintext is never returned.

    Args:
        slug (str):
        key (str):
        guard (bool | Unset):
        scope (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ConfigRollbackResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            key=key,
            client=client,
            guard=guard,
            scope=scope,
        )
    ).parsed
