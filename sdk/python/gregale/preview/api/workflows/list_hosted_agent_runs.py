from http import HTTPStatus
from typing import Any
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.hosted_agent_run_list import HostedAgentRunList
from ...models.list_hosted_agent_runs_state import ListHostedAgentRunsState
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    *,
    agent: str | Unset = UNSET,
    tenant: UUID | Unset = UNSET,
    state: ListHostedAgentRunsState | Unset = UNSET,
    before: UUID | Unset = UNSET,
    limit: int | Unset = 50,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["agent"] = agent

    json_tenant: str | Unset = UNSET
    if not isinstance(tenant, Unset):
        json_tenant = str(tenant)
    params["tenant"] = json_tenant

    json_state: str | Unset = UNSET
    if not isinstance(state, Unset):
        json_state = state

    params["state"] = json_state

    json_before: str | Unset = UNSET
    if not isinstance(before, Unset):
        json_before = str(before)
    params["before"] = json_before

    params["limit"] = limit

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/agent-runs",
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> HostedAgentRunList | Problem | None:
    if response.status_code == 200:
        response_200 = HostedAgentRunList.from_dict(response.json())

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
) -> Response[HostedAgentRunList | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    *,
    client: AuthenticatedClient | Client,
    agent: str | Unset = UNSET,
    tenant: UUID | Unset = UNSET,
    state: ListHostedAgentRunsState | Unset = UNSET,
    before: UUID | Unset = UNSET,
    limit: int | Unset = 50,
) -> Response[HostedAgentRunList | Problem]:
    """List hosted runs for the signed-in account, newest first.

     Requires hosted agent access and read scope. The awaiting_approval filter selects running agents
    with at least one open tool request. The underlying run state remains running.

    Args:
        agent (str | Unset):
        tenant (UUID | Unset):
        state (ListHostedAgentRunsState | Unset):
        before (UUID | Unset):
        limit (int | Unset):  Default: 50.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[HostedAgentRunList | Problem]
    """

    kwargs = _get_kwargs(
        agent=agent,
        tenant=tenant,
        state=state,
        before=before,
        limit=limit,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    *,
    client: AuthenticatedClient | Client,
    agent: str | Unset = UNSET,
    tenant: UUID | Unset = UNSET,
    state: ListHostedAgentRunsState | Unset = UNSET,
    before: UUID | Unset = UNSET,
    limit: int | Unset = 50,
) -> HostedAgentRunList | Problem | None:
    """List hosted runs for the signed-in account, newest first.

     Requires hosted agent access and read scope. The awaiting_approval filter selects running agents
    with at least one open tool request. The underlying run state remains running.

    Args:
        agent (str | Unset):
        tenant (UUID | Unset):
        state (ListHostedAgentRunsState | Unset):
        before (UUID | Unset):
        limit (int | Unset):  Default: 50.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        HostedAgentRunList | Problem
    """

    return sync_detailed(
        client=client,
        agent=agent,
        tenant=tenant,
        state=state,
        before=before,
        limit=limit,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient | Client,
    agent: str | Unset = UNSET,
    tenant: UUID | Unset = UNSET,
    state: ListHostedAgentRunsState | Unset = UNSET,
    before: UUID | Unset = UNSET,
    limit: int | Unset = 50,
) -> Response[HostedAgentRunList | Problem]:
    """List hosted runs for the signed-in account, newest first.

     Requires hosted agent access and read scope. The awaiting_approval filter selects running agents
    with at least one open tool request. The underlying run state remains running.

    Args:
        agent (str | Unset):
        tenant (UUID | Unset):
        state (ListHostedAgentRunsState | Unset):
        before (UUID | Unset):
        limit (int | Unset):  Default: 50.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[HostedAgentRunList | Problem]
    """

    kwargs = _get_kwargs(
        agent=agent,
        tenant=tenant,
        state=state,
        before=before,
        limit=limit,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    *,
    client: AuthenticatedClient | Client,
    agent: str | Unset = UNSET,
    tenant: UUID | Unset = UNSET,
    state: ListHostedAgentRunsState | Unset = UNSET,
    before: UUID | Unset = UNSET,
    limit: int | Unset = 50,
) -> HostedAgentRunList | Problem | None:
    """List hosted runs for the signed-in account, newest first.

     Requires hosted agent access and read scope. The awaiting_approval filter selects running agents
    with at least one open tool request. The underlying run state remains running.

    Args:
        agent (str | Unset):
        tenant (UUID | Unset):
        state (ListHostedAgentRunsState | Unset):
        before (UUID | Unset):
        limit (int | Unset):  Default: 50.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        HostedAgentRunList | Problem
    """

    return (
        await asyncio_detailed(
            client=client,
            agent=agent,
            tenant=tenant,
            state=state,
            before=before,
            limit=limit,
        )
    ).parsed
