from http import HTTPStatus
from typing import Any

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.agent_connection_limits_response import AgentConnectionLimitsResponse
from ...models.problem import Problem
from ...types import Response


def _get_kwargs() -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/agent-connections/self/limits",
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> AgentConnectionLimitsResponse | Problem | None:
    if response.status_code == 200:
        response_200 = AgentConnectionLimitsResponse.from_dict(response.json())

        return response_200

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 403:
        response_403 = Problem.from_dict(response.json())

        return response_403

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
    *,
    client: AuthenticatedClient | Client,
) -> Response[AgentConnectionLimitsResponse | Problem]:
    """Read the calling agent's own limits.

     The runaway guardrails that apply to the calling agent key: open
    sandboxes, open sandboxes per keyless CI run, writes a minute, the
    failure breaker and any pause. Only an agent key can call it.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AgentConnectionLimitsResponse | Problem]
    """

    kwargs = _get_kwargs()

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    *,
    client: AuthenticatedClient | Client,
) -> AgentConnectionLimitsResponse | Problem | None:
    """Read the calling agent's own limits.

     The runaway guardrails that apply to the calling agent key: open
    sandboxes, open sandboxes per keyless CI run, writes a minute, the
    failure breaker and any pause. Only an agent key can call it.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AgentConnectionLimitsResponse | Problem
    """

    return sync_detailed(
        client=client,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient | Client,
) -> Response[AgentConnectionLimitsResponse | Problem]:
    """Read the calling agent's own limits.

     The runaway guardrails that apply to the calling agent key: open
    sandboxes, open sandboxes per keyless CI run, writes a minute, the
    failure breaker and any pause. Only an agent key can call it.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AgentConnectionLimitsResponse | Problem]
    """

    kwargs = _get_kwargs()

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    *,
    client: AuthenticatedClient | Client,
) -> AgentConnectionLimitsResponse | Problem | None:
    """Read the calling agent's own limits.

     The runaway guardrails that apply to the calling agent key: open
    sandboxes, open sandboxes per keyless CI run, writes a minute, the
    failure breaker and any pause. Only an agent key can call it.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AgentConnectionLimitsResponse | Problem
    """

    return (
        await asyncio_detailed(
            client=client,
        )
    ).parsed
