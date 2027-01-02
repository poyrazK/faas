from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.hosted_agent_run_memory_list import HostedAgentRunMemoryList
from ...models.list_hosted_agent_memories_state import (
    ListHostedAgentMemoriesState,
)
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    agent: str,
    *,
    tenant: str | Unset = UNSET,
    state: ListHostedAgentMemoriesState | Unset = UNSET,
    after: str | Unset = UNSET,
    limit: int | Unset = 50,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["tenant"] = tenant

    json_state: str | Unset = UNSET
    if not isinstance(state, Unset):
        json_state = state

    params["state"] = json_state

    params["after"] = after

    params["limit"] = limit

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/agents/{agent}/memories".format(
            agent=quote(str(agent), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> HostedAgentRunMemoryList | Problem | None:
    if response.status_code == 200:
        response_200 = HostedAgentRunMemoryList.from_dict(response.json())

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
) -> Response[HostedAgentRunMemoryList | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    agent: str,
    *,
    client: AuthenticatedClient | Client,
    tenant: str | Unset = UNSET,
    state: ListHostedAgentMemoriesState | Unset = UNSET,
    after: str | Unset = UNSET,
    limit: int | Unset = 50,
) -> Response[HostedAgentRunMemoryList | Problem]:
    """List what a hosted agent remembers.

    Args:
        agent (str):
        tenant (str | Unset):
        state (ListHostedAgentMemoriesState | Unset):
        after (str | Unset):
        limit (int | Unset):  Default: 50.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[HostedAgentRunMemoryList | Problem]
    """

    kwargs = _get_kwargs(
        agent=agent,
        tenant=tenant,
        state=state,
        after=after,
        limit=limit,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    agent: str,
    *,
    client: AuthenticatedClient | Client,
    tenant: str | Unset = UNSET,
    state: ListHostedAgentMemoriesState | Unset = UNSET,
    after: str | Unset = UNSET,
    limit: int | Unset = 50,
) -> HostedAgentRunMemoryList | Problem | None:
    """List what a hosted agent remembers.

    Args:
        agent (str):
        tenant (str | Unset):
        state (ListHostedAgentMemoriesState | Unset):
        after (str | Unset):
        limit (int | Unset):  Default: 50.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        HostedAgentRunMemoryList | Problem
    """

    return sync_detailed(
        agent=agent,
        client=client,
        tenant=tenant,
        state=state,
        after=after,
        limit=limit,
    ).parsed


async def asyncio_detailed(
    agent: str,
    *,
    client: AuthenticatedClient | Client,
    tenant: str | Unset = UNSET,
    state: ListHostedAgentMemoriesState | Unset = UNSET,
    after: str | Unset = UNSET,
    limit: int | Unset = 50,
) -> Response[HostedAgentRunMemoryList | Problem]:
    """List what a hosted agent remembers.

    Args:
        agent (str):
        tenant (str | Unset):
        state (ListHostedAgentMemoriesState | Unset):
        after (str | Unset):
        limit (int | Unset):  Default: 50.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[HostedAgentRunMemoryList | Problem]
    """

    kwargs = _get_kwargs(
        agent=agent,
        tenant=tenant,
        state=state,
        after=after,
        limit=limit,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    agent: str,
    *,
    client: AuthenticatedClient | Client,
    tenant: str | Unset = UNSET,
    state: ListHostedAgentMemoriesState | Unset = UNSET,
    after: str | Unset = UNSET,
    limit: int | Unset = 50,
) -> HostedAgentRunMemoryList | Problem | None:
    """List what a hosted agent remembers.

    Args:
        agent (str):
        tenant (str | Unset):
        state (ListHostedAgentMemoriesState | Unset):
        after (str | Unset):
        limit (int | Unset):  Default: 50.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        HostedAgentRunMemoryList | Problem
    """

    return (
        await asyncio_detailed(
            agent=agent,
            client=client,
            tenant=tenant,
            state=state,
            after=after,
            limit=limit,
        )
    ).parsed
