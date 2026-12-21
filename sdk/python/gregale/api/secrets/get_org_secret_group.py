from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.secret_group_response import SecretGroupResponse
from ...types import Response


def _get_kwargs(
    organization: str,
    name: str,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/secret-groups/{name}".format(
            organization=quote(str(organization), safe=""),
            name=quote(str(name), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | SecretGroupResponse | None:
    if response.status_code == 200:
        response_200 = SecretGroupResponse.from_dict(response.json())

        return response_200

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


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | SecretGroupResponse]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | SecretGroupResponse]:
    """Read a secret group of an organization and its keys.

     Metadata of the organization group and its keys; values are write-only and never returned.

    Args:
        organization (str):
        name (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SecretGroupResponse]
    """

    kwargs = _get_kwargs(
        organization=organization,
        name=name,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | SecretGroupResponse | None:
    """Read a secret group of an organization and its keys.

     Metadata of the organization group and its keys; values are write-only and never returned.

    Args:
        organization (str):
        name (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SecretGroupResponse
    """

    return sync_detailed(
        organization=organization,
        name=name,
        client=client,
    ).parsed


async def asyncio_detailed(
    organization: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | SecretGroupResponse]:
    """Read a secret group of an organization and its keys.

     Metadata of the organization group and its keys; values are write-only and never returned.

    Args:
        organization (str):
        name (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SecretGroupResponse]
    """

    kwargs = _get_kwargs(
        organization=organization,
        name=name,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | SecretGroupResponse | None:
    """Read a secret group of an organization and its keys.

     Metadata of the organization group and its keys; values are write-only and never returned.

    Args:
        organization (str):
        name (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SecretGroupResponse
    """

    return (
        await asyncio_detailed(
            organization=organization,
            name=name,
            client=client,
        )
    ).parsed
