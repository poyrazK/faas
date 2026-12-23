from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.agent_connection_limits_request import AgentConnectionLimitsRequest
from ...models.agent_connection_limits_response import AgentConnectionLimitsResponse
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    id: str,
    *,
    body: AgentConnectionLimitsRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/agent-connections/{id}/limits".format(
            id=quote(str(id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> AgentConnectionLimitsResponse | Problem | None:
    if response.status_code == 200:
        response_200 = AgentConnectionLimitsResponse.from_dict(response.json())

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
) -> Response[AgentConnectionLimitsResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: AgentConnectionLimitsRequest,
) -> Response[AgentConnectionLimitsResponse | Problem]:
    """Set a connected agent's limits or resume it.

     Changes the agent's limits within the plan's ceilings. A field left
    out keeps its setting; null returns it to the plan's default; default
    returns every limit to the defaults; resume ends a pause the failure
    breaker started. Needs an admin credential; an agent cannot change its
    own limits.

    Args:
        id (str):
        body (AgentConnectionLimitsRequest): Changes an agent connection's limits: a field left
            out keeps its setting, null returns it to the plan's default.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AgentConnectionLimitsResponse | Problem]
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
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: AgentConnectionLimitsRequest,
) -> AgentConnectionLimitsResponse | Problem | None:
    """Set a connected agent's limits or resume it.

     Changes the agent's limits within the plan's ceilings. A field left
    out keeps its setting; null returns it to the plan's default; default
    returns every limit to the defaults; resume ends a pause the failure
    breaker started. Needs an admin credential; an agent cannot change its
    own limits.

    Args:
        id (str):
        body (AgentConnectionLimitsRequest): Changes an agent connection's limits: a field left
            out keeps its setting, null returns it to the plan's default.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AgentConnectionLimitsResponse | Problem
    """

    return sync_detailed(
        id=id,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: AgentConnectionLimitsRequest,
) -> Response[AgentConnectionLimitsResponse | Problem]:
    """Set a connected agent's limits or resume it.

     Changes the agent's limits within the plan's ceilings. A field left
    out keeps its setting; null returns it to the plan's default; default
    returns every limit to the defaults; resume ends a pause the failure
    breaker started. Needs an admin credential; an agent cannot change its
    own limits.

    Args:
        id (str):
        body (AgentConnectionLimitsRequest): Changes an agent connection's limits: a field left
            out keeps its setting, null returns it to the plan's default.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AgentConnectionLimitsResponse | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: AgentConnectionLimitsRequest,
) -> AgentConnectionLimitsResponse | Problem | None:
    """Set a connected agent's limits or resume it.

     Changes the agent's limits within the plan's ceilings. A field left
    out keeps its setting; null returns it to the plan's default; default
    returns every limit to the defaults; resume ends a pause the failure
    breaker started. Needs an admin credential; an agent cannot change its
    own limits.

    Args:
        id (str):
        body (AgentConnectionLimitsRequest): Changes an agent connection's limits: a field left
            out keeps its setting, null returns it to the plan's default.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AgentConnectionLimitsResponse | Problem
    """

    return (
        await asyncio_detailed(
            id=id,
            client=client,
            body=body,
        )
    ).parsed
