from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.secret_history_purge_response import SecretHistoryPurgeResponse
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    key: str,
    *,
    scope: str | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["scope"] = scope

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "delete",
        "url": "/v1/apps/{slug}/secrets/{key}/versions".format(
            slug=quote(str(slug), safe=""),
            key=quote(str(key), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | SecretHistoryPurgeResponse | None:
    if response.status_code == 200:
        response_200 = SecretHistoryPurgeResponse.from_dict(response.json())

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
) -> Response[Problem | SecretHistoryPurgeResponse]:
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
    scope: str | Unset = UNSET,
) -> Response[Problem | SecretHistoryPurgeResponse]:
    """Destroy a sealed secret's retained earlier values.

     Deletes every retained earlier value of the key and keeps its current
    value, so a leaked value can be destroyed after a rotation without
    removing the key the app still reads. `undo` and rollbacks can no
    longer restore the destroyed values. No configuration changes, so no
    config revision is written. A key with no earlier values purges
    nothing.

    Args:
        slug (str):
        key (str):
        scope (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SecretHistoryPurgeResponse]
    """

    kwargs = _get_kwargs(
        slug=slug,
        key=key,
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
    scope: str | Unset = UNSET,
) -> Problem | SecretHistoryPurgeResponse | None:
    """Destroy a sealed secret's retained earlier values.

     Deletes every retained earlier value of the key and keeps its current
    value, so a leaked value can be destroyed after a rotation without
    removing the key the app still reads. `undo` and rollbacks can no
    longer restore the destroyed values. No configuration changes, so no
    config revision is written. A key with no earlier values purges
    nothing.

    Args:
        slug (str):
        key (str):
        scope (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SecretHistoryPurgeResponse
    """

    return sync_detailed(
        slug=slug,
        key=key,
        client=client,
        scope=scope,
    ).parsed


async def asyncio_detailed(
    slug: str,
    key: str,
    *,
    client: AuthenticatedClient | Client,
    scope: str | Unset = UNSET,
) -> Response[Problem | SecretHistoryPurgeResponse]:
    """Destroy a sealed secret's retained earlier values.

     Deletes every retained earlier value of the key and keeps its current
    value, so a leaked value can be destroyed after a rotation without
    removing the key the app still reads. `undo` and rollbacks can no
    longer restore the destroyed values. No configuration changes, so no
    config revision is written. A key with no earlier values purges
    nothing.

    Args:
        slug (str):
        key (str):
        scope (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SecretHistoryPurgeResponse]
    """

    kwargs = _get_kwargs(
        slug=slug,
        key=key,
        scope=scope,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    key: str,
    *,
    client: AuthenticatedClient | Client,
    scope: str | Unset = UNSET,
) -> Problem | SecretHistoryPurgeResponse | None:
    """Destroy a sealed secret's retained earlier values.

     Deletes every retained earlier value of the key and keeps its current
    value, so a leaked value can be destroyed after a rotation without
    removing the key the app still reads. `undo` and rollbacks can no
    longer restore the destroyed values. No configuration changes, so no
    config revision is written. A key with no earlier values purges
    nothing.

    Args:
        slug (str):
        key (str):
        scope (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SecretHistoryPurgeResponse
    """

    return (
        await asyncio_detailed(
            slug=slug,
            key=key,
            client=client,
            scope=scope,
        )
    ).parsed
