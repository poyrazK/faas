from http import HTTPStatus
from typing import Any, cast
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.agent_mcpo_auth_binding import AgentMCPOAuthBinding
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    id: UUID,
    *,
    body: AgentMCPOAuthBinding,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/agent-tools/mcp/connections/{id}".format(
            id=quote(str(id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> AgentMCPOAuthBinding | Any | Problem | None:
    if response.status_code == 200:
        response_200 = AgentMCPOAuthBinding.from_dict(response.json())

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
        response_409 = cast(Any, None)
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
) -> Response[AgentMCPOAuthBinding | Any | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: AgentMCPOAuthBinding,
) -> Response[AgentMCPOAuthBinding | Any | Problem]:
    """Bind a guided execution OAuth connection to one hosted agent inbox.

     Requires the agents capability, hosted OAuth actions and an unscoped personal administrator key. The
    OAuth resource must be the exact HTTPS MCP endpoint. Each tool call requires separate approval in
    the owner's dashboard.

    Args:
        id (UUID):
        body (AgentMCPOAuthBinding): Immutable delegation of a guided OAuth connection and its
            allowed tools to one hosted agent inbox.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AgentMCPOAuthBinding | Any | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: AgentMCPOAuthBinding,
) -> AgentMCPOAuthBinding | Any | Problem | None:
    """Bind a guided execution OAuth connection to one hosted agent inbox.

     Requires the agents capability, hosted OAuth actions and an unscoped personal administrator key. The
    OAuth resource must be the exact HTTPS MCP endpoint. Each tool call requires separate approval in
    the owner's dashboard.

    Args:
        id (UUID):
        body (AgentMCPOAuthBinding): Immutable delegation of a guided OAuth connection and its
            allowed tools to one hosted agent inbox.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AgentMCPOAuthBinding | Any | Problem
    """

    return sync_detailed(
        id=id,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: AgentMCPOAuthBinding,
) -> Response[AgentMCPOAuthBinding | Any | Problem]:
    """Bind a guided execution OAuth connection to one hosted agent inbox.

     Requires the agents capability, hosted OAuth actions and an unscoped personal administrator key. The
    OAuth resource must be the exact HTTPS MCP endpoint. Each tool call requires separate approval in
    the owner's dashboard.

    Args:
        id (UUID):
        body (AgentMCPOAuthBinding): Immutable delegation of a guided OAuth connection and its
            allowed tools to one hosted agent inbox.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AgentMCPOAuthBinding | Any | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: AgentMCPOAuthBinding,
) -> AgentMCPOAuthBinding | Any | Problem | None:
    """Bind a guided execution OAuth connection to one hosted agent inbox.

     Requires the agents capability, hosted OAuth actions and an unscoped personal administrator key. The
    OAuth resource must be the exact HTTPS MCP endpoint. Each tool call requires separate approval in
    the owner's dashboard.

    Args:
        id (UUID):
        body (AgentMCPOAuthBinding): Immutable delegation of a guided OAuth connection and its
            allowed tools to one hosted agent inbox.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AgentMCPOAuthBinding | Any | Problem
    """

    return (
        await asyncio_detailed(
            id=id,
            client=client,
            body=body,
        )
    ).parsed
