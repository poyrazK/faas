from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.mcp_server_status_response import MCPServerStatusResponse
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    days: int | Unset = 7,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["days"] = days

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/mcp-status".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> MCPServerStatusResponse | Problem | None:
    if response.status_code == 200:
        response_200 = MCPServerStatusResponse.from_dict(response.json())

        return response_200

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 403:
        response_403 = Problem.from_dict(response.json())

        return response_403

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 422:
        response_422 = Problem.from_dict(response.json())

        return response_422

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[MCPServerStatusResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    days: int | Unset = 7,
) -> Response[MCPServerStatusResponse | Problem]:
    """Availability, error rate and latency of a sold MCP server from its consumers' real calls.

     Sums the app's consumer calls over the last `days` UTC days, today to
    date included, and per day. Refusals the gateway authored (auth,
    limits, spend caps) are left out of `counted`. Availability is
    100 × (1 − platform_errors / counted); error_percent also counts the
    5xx the server returned. Latency covers calls the server answered.
    enough_calls is false below 20 counted calls per day. No synthetic
    probes: an idle server reports no calls. Needs the MCP server status
    release.

    Args:
        slug (str):
        days (int | Unset):  Default: 7.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[MCPServerStatusResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        days=days,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    days: int | Unset = 7,
) -> MCPServerStatusResponse | Problem | None:
    """Availability, error rate and latency of a sold MCP server from its consumers' real calls.

     Sums the app's consumer calls over the last `days` UTC days, today to
    date included, and per day. Refusals the gateway authored (auth,
    limits, spend caps) are left out of `counted`. Availability is
    100 × (1 − platform_errors / counted); error_percent also counts the
    5xx the server returned. Latency covers calls the server answered.
    enough_calls is false below 20 counted calls per day. No synthetic
    probes: an idle server reports no calls. Needs the MCP server status
    release.

    Args:
        slug (str):
        days (int | Unset):  Default: 7.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        MCPServerStatusResponse | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        days=days,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    days: int | Unset = 7,
) -> Response[MCPServerStatusResponse | Problem]:
    """Availability, error rate and latency of a sold MCP server from its consumers' real calls.

     Sums the app's consumer calls over the last `days` UTC days, today to
    date included, and per day. Refusals the gateway authored (auth,
    limits, spend caps) are left out of `counted`. Availability is
    100 × (1 − platform_errors / counted); error_percent also counts the
    5xx the server returned. Latency covers calls the server answered.
    enough_calls is false below 20 counted calls per day. No synthetic
    probes: an idle server reports no calls. Needs the MCP server status
    release.

    Args:
        slug (str):
        days (int | Unset):  Default: 7.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[MCPServerStatusResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        days=days,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    days: int | Unset = 7,
) -> MCPServerStatusResponse | Problem | None:
    """Availability, error rate and latency of a sold MCP server from its consumers' real calls.

     Sums the app's consumer calls over the last `days` UTC days, today to
    date included, and per day. Refusals the gateway authored (auth,
    limits, spend caps) are left out of `counted`. Availability is
    100 × (1 − platform_errors / counted); error_percent also counts the
    5xx the server returned. Latency covers calls the server answered.
    enough_calls is false below 20 counted calls per day. No synthetic
    probes: an idle server reports no calls. Needs the MCP server status
    release.

    Args:
        slug (str):
        days (int | Unset):  Default: 7.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        MCPServerStatusResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            days=days,
        )
    ).parsed
