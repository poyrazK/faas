from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.change_hosted_agent_run_memory_request import ChangeHostedAgentRunMemoryRequest
from ...models.hosted_agent_run_memory import HostedAgentRunMemory
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    agent: str,
    memory: UUID,
    *,
    body: ChangeHostedAgentRunMemoryRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "patch",
        "url": "/v1/agents/{agent}/memories/{memory}".format(
            agent=quote(str(agent), safe=""),
            memory=quote(str(memory), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> HostedAgentRunMemory | Problem | None:
    if response.status_code == 200:
        response_200 = HostedAgentRunMemory.from_dict(response.json())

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

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[HostedAgentRunMemory | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    agent: str,
    memory: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ChangeHostedAgentRunMemoryRequest,
) -> Response[HostedAgentRunMemory | Problem]:
    """Edit or accept a remembered fact.

    Args:
        agent (str):
        memory (UUID):
        body (ChangeHostedAgentRunMemoryRequest): A new text for a remembered fact, a state of
            active to accept a pending one, or both.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[HostedAgentRunMemory | Problem]
    """

    kwargs = _get_kwargs(
        agent=agent,
        memory=memory,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    agent: str,
    memory: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ChangeHostedAgentRunMemoryRequest,
) -> HostedAgentRunMemory | Problem | None:
    """Edit or accept a remembered fact.

    Args:
        agent (str):
        memory (UUID):
        body (ChangeHostedAgentRunMemoryRequest): A new text for a remembered fact, a state of
            active to accept a pending one, or both.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        HostedAgentRunMemory | Problem
    """

    return sync_detailed(
        agent=agent,
        memory=memory,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    agent: str,
    memory: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ChangeHostedAgentRunMemoryRequest,
) -> Response[HostedAgentRunMemory | Problem]:
    """Edit or accept a remembered fact.

    Args:
        agent (str):
        memory (UUID):
        body (ChangeHostedAgentRunMemoryRequest): A new text for a remembered fact, a state of
            active to accept a pending one, or both.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[HostedAgentRunMemory | Problem]
    """

    kwargs = _get_kwargs(
        agent=agent,
        memory=memory,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    agent: str,
    memory: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ChangeHostedAgentRunMemoryRequest,
) -> HostedAgentRunMemory | Problem | None:
    """Edit or accept a remembered fact.

    Args:
        agent (str):
        memory (UUID):
        body (ChangeHostedAgentRunMemoryRequest): A new text for a remembered fact, a state of
            active to accept a pending one, or both.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        HostedAgentRunMemory | Problem
    """

    return (
        await asyncio_detailed(
            agent=agent,
            memory=memory,
            client=client,
            body=body,
        )
    ).parsed
