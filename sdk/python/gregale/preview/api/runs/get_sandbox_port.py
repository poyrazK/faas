from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.sandbox_port import SandboxPort
from ...types import Response


def _get_kwargs(
    id: UUID,
    port: int,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/sandboxes/{id}/ports/{port}".format(
            id=quote(str(id), safe=""),
            port=quote(str(port), safe=""),
        ),
    }

    return _kwargs


def _parse_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> Problem | SandboxPort | None:
    if response.status_code == 200:
        response_200 = SandboxPort.from_dict(response.json())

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

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | SandboxPort]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    id: UUID,
    port: int,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | SandboxPort]:
    """Read an exposed sandbox port.

    Args:
        id (UUID):
        port (int):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SandboxPort]
    """

    kwargs = _get_kwargs(
        id=id,
        port=port,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    id: UUID,
    port: int,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | SandboxPort | None:
    """Read an exposed sandbox port.

    Args:
        id (UUID):
        port (int):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SandboxPort
    """

    return sync_detailed(
        id=id,
        port=port,
        client=client,
    ).parsed


async def asyncio_detailed(
    id: UUID,
    port: int,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | SandboxPort]:
    """Read an exposed sandbox port.

    Args:
        id (UUID):
        port (int):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SandboxPort]
    """

    kwargs = _get_kwargs(
        id=id,
        port=port,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: UUID,
    port: int,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | SandboxPort | None:
    """Read an exposed sandbox port.

    Args:
        id (UUID):
        port (int):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SandboxPort
    """

    return (
        await asyncio_detailed(
            id=id,
            port=port,
            client=client,
        )
    ).parsed
