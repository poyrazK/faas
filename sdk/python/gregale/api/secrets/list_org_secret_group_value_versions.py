from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.secret_group_value_versions_response import SecretGroupValueVersionsResponse
from ...types import Response


def _get_kwargs(
    organization: str,
    name: str,
    key: str,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/secret-groups/{name}/values/{key}/versions".format(
            organization=quote(str(organization), safe=""),
            name=quote(str(name), safe=""),
            key=quote(str(key), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | SecretGroupValueVersionsResponse | None:
    if response.status_code == 200:
        response_200 = SecretGroupValueVersionsResponse.from_dict(response.json())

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

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | SecretGroupValueVersionsResponse]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    name: str,
    key: str,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | SecretGroupValueVersionsResponse]:
    """List the retained earlier values of a key of a secret group of an organization.

     The organization group key's current metadata and its earlier values, newest first:
    metadata only, never a value. Earlier values are kept for 30 days, at
    most 10 per key; unsetting the key with `purge_history=true` or
    deleting the group destroys them.

    Args:
        organization (str):
        name (str):
        key (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SecretGroupValueVersionsResponse]
    """

    kwargs = _get_kwargs(
        organization=organization,
        name=name,
        key=key,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    name: str,
    key: str,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | SecretGroupValueVersionsResponse | None:
    """List the retained earlier values of a key of a secret group of an organization.

     The organization group key's current metadata and its earlier values, newest first:
    metadata only, never a value. Earlier values are kept for 30 days, at
    most 10 per key; unsetting the key with `purge_history=true` or
    deleting the group destroys them.

    Args:
        organization (str):
        name (str):
        key (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SecretGroupValueVersionsResponse
    """

    return sync_detailed(
        organization=organization,
        name=name,
        key=key,
        client=client,
    ).parsed


async def asyncio_detailed(
    organization: str,
    name: str,
    key: str,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | SecretGroupValueVersionsResponse]:
    """List the retained earlier values of a key of a secret group of an organization.

     The organization group key's current metadata and its earlier values, newest first:
    metadata only, never a value. Earlier values are kept for 30 days, at
    most 10 per key; unsetting the key with `purge_history=true` or
    deleting the group destroys them.

    Args:
        organization (str):
        name (str):
        key (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SecretGroupValueVersionsResponse]
    """

    kwargs = _get_kwargs(
        organization=organization,
        name=name,
        key=key,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    name: str,
    key: str,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | SecretGroupValueVersionsResponse | None:
    """List the retained earlier values of a key of a secret group of an organization.

     The organization group key's current metadata and its earlier values, newest first:
    metadata only, never a value. Earlier values are kept for 30 days, at
    most 10 per key; unsetting the key with `purge_history=true` or
    deleting the group destroys them.

    Args:
        organization (str):
        name (str):
        key (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SecretGroupValueVersionsResponse
    """

    return (
        await asyncio_detailed(
            organization=organization,
            name=name,
            key=key,
            client=client,
        )
    ).parsed
