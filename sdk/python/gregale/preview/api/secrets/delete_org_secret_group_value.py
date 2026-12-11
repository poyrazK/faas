from http import HTTPStatus
from typing import Any, cast
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    name: str,
    key: str,
    *,
    purge_history: bool | Unset = False,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["purge_history"] = purge_history

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "delete",
        "url": "/v1/orgs/{organization}/secret-groups/{name}/values/{key}".format(
            organization=quote(str(organization), safe=""),
            name=quote(str(name), safe=""),
            key=quote(str(key), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> Any | Problem | None:
    if response.status_code == 204:
        response_204 = cast(Any, None)
        return response_204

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

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> Response[Any | Problem]:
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
    purge_history: bool | Unset = False,
) -> Response[Any | Problem]:
    """Remove a key from a secret group of an organization.

     Removes one key and its value from the organization group.

    Args:
        organization (str):
        name (str):
        key (str):
        purge_history (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Any | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        name=name,
        key=key,
        purge_history=purge_history,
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
    purge_history: bool | Unset = False,
) -> Any | Problem | None:
    """Remove a key from a secret group of an organization.

     Removes one key and its value from the organization group.

    Args:
        organization (str):
        name (str):
        key (str):
        purge_history (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Any | Problem
    """

    return sync_detailed(
        organization=organization,
        name=name,
        key=key,
        client=client,
        purge_history=purge_history,
    ).parsed


async def asyncio_detailed(
    organization: str,
    name: str,
    key: str,
    *,
    client: AuthenticatedClient | Client,
    purge_history: bool | Unset = False,
) -> Response[Any | Problem]:
    """Remove a key from a secret group of an organization.

     Removes one key and its value from the organization group.

    Args:
        organization (str):
        name (str):
        key (str):
        purge_history (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Any | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        name=name,
        key=key,
        purge_history=purge_history,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    name: str,
    key: str,
    *,
    client: AuthenticatedClient | Client,
    purge_history: bool | Unset = False,
) -> Any | Problem | None:
    """Remove a key from a secret group of an organization.

     Removes one key and its value from the organization group.

    Args:
        organization (str):
        name (str):
        key (str):
        purge_history (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Any | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            name=name,
            key=key,
            client=client,
            purge_history=purge_history,
        )
    ).parsed
