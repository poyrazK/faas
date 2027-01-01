from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.hosted_agent_run_event_list import HostedAgentRunEventList
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    id: UUID,
    *,
    after: int | Unset = 0,
    limit: int | Unset = 50,
    last_event_id: int | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}
    if not isinstance(last_event_id, Unset):
        headers["Last-Event-ID"] = str(last_event_id)

    params: dict[str, Any] = {}

    params["after"] = after

    params["limit"] = limit

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/agent-runs/{id}/events".format(
            id=quote(str(id), safe=""),
        ),
        "params": params,
    }

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> HostedAgentRunEventList | Problem | None:
    if response.status_code == 200:
        response_200 = HostedAgentRunEventList.from_dict(response.json())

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
) -> Response[HostedAgentRunEventList | Problem]:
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
    after: int | Unset = 0,
    limit: int | Unset = 50,
    last_event_id: int | Unset = UNSET,
) -> Response[HostedAgentRunEventList | Problem]:
    """Read or follow a run's timeline.

     The run's state changes, tool calls, approvals, model calls and
    output volume in one order. Events hold metadata only: no prompts,
    tool arguments, results or output text. An event with `has_content`
    has them at `/v1/agent-runs/{id}/events/{seq}/content`. With `Accept:
    text/event-stream` the response follows the run: each event is sent
    with its `seq` as the event ID, and an `end` event closes the stream
    once the run has ended. A stream closes after 5 minutes; reconnect
    with `Last-Event-ID` to continue without a gap. Requires hosted
    agent access and read scope.

    Args:
        id (UUID):
        after (int | Unset):  Default: 0.
        limit (int | Unset):  Default: 50.
        last_event_id (int | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[HostedAgentRunEventList | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        after=after,
        limit=limit,
        last_event_id=last_event_id,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    after: int | Unset = 0,
    limit: int | Unset = 50,
    last_event_id: int | Unset = UNSET,
) -> HostedAgentRunEventList | Problem | None:
    """Read or follow a run's timeline.

     The run's state changes, tool calls, approvals, model calls and
    output volume in one order. Events hold metadata only: no prompts,
    tool arguments, results or output text. An event with `has_content`
    has them at `/v1/agent-runs/{id}/events/{seq}/content`. With `Accept:
    text/event-stream` the response follows the run: each event is sent
    with its `seq` as the event ID, and an `end` event closes the stream
    once the run has ended. A stream closes after 5 minutes; reconnect
    with `Last-Event-ID` to continue without a gap. Requires hosted
    agent access and read scope.

    Args:
        id (UUID):
        after (int | Unset):  Default: 0.
        limit (int | Unset):  Default: 50.
        last_event_id (int | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        HostedAgentRunEventList | Problem
    """

    return sync_detailed(
        id=id,
        client=client,
        after=after,
        limit=limit,
        last_event_id=last_event_id,
    ).parsed


async def asyncio_detailed(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    after: int | Unset = 0,
    limit: int | Unset = 50,
    last_event_id: int | Unset = UNSET,
) -> Response[HostedAgentRunEventList | Problem]:
    """Read or follow a run's timeline.

     The run's state changes, tool calls, approvals, model calls and
    output volume in one order. Events hold metadata only: no prompts,
    tool arguments, results or output text. An event with `has_content`
    has them at `/v1/agent-runs/{id}/events/{seq}/content`. With `Accept:
    text/event-stream` the response follows the run: each event is sent
    with its `seq` as the event ID, and an `end` event closes the stream
    once the run has ended. A stream closes after 5 minutes; reconnect
    with `Last-Event-ID` to continue without a gap. Requires hosted
    agent access and read scope.

    Args:
        id (UUID):
        after (int | Unset):  Default: 0.
        limit (int | Unset):  Default: 50.
        last_event_id (int | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[HostedAgentRunEventList | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        after=after,
        limit=limit,
        last_event_id=last_event_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    after: int | Unset = 0,
    limit: int | Unset = 50,
    last_event_id: int | Unset = UNSET,
) -> HostedAgentRunEventList | Problem | None:
    """Read or follow a run's timeline.

     The run's state changes, tool calls, approvals, model calls and
    output volume in one order. Events hold metadata only: no prompts,
    tool arguments, results or output text. An event with `has_content`
    has them at `/v1/agent-runs/{id}/events/{seq}/content`. With `Accept:
    text/event-stream` the response follows the run: each event is sent
    with its `seq` as the event ID, and an `end` event closes the stream
    once the run has ended. A stream closes after 5 minutes; reconnect
    with `Last-Event-ID` to continue without a gap. Requires hosted
    agent access and read scope.

    Args:
        id (UUID):
        after (int | Unset):  Default: 0.
        limit (int | Unset):  Default: 50.
        last_event_id (int | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        HostedAgentRunEventList | Problem
    """

    return (
        await asyncio_detailed(
            id=id,
            client=client,
            after=after,
            limit=limit,
            last_event_id=last_event_id,
        )
    ).parsed
