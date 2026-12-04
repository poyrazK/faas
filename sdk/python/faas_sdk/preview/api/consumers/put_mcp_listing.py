from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.mcp_listing_response import MCPListingResponse
from ...models.problem import Problem
from ...models.put_mcp_listing_request import PutMCPListingRequest
from ...types import Response


def _get_kwargs(
    slug: str,
    *,
    body: PutMCPListingRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/apps/{slug}/mcp-listing".format(
            slug=quote(str(slug), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> MCPListingResponse | Problem | None:
    if response.status_code == 200:
        response_200 = MCPListingResponse.from_dict(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 413:
        response_413 = Problem.from_dict(response.json())

        return response_413

    if response.status_code == 422:
        response_422 = Problem.from_dict(response.json())

        return response_422

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[MCPListingResponse | Problem]:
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
    body: PutMCPListingRequest,
) -> Response[MCPListingResponse | Problem]:
    """Publish or refresh a sold MCP server's public listing.

     Publishes the server's title, summary, endpoint and tools as they are
    now; the page shows this snapshot until the next publish, which bumps
    version. The endpoint must be https on the app's own host. The page
    serves while the app takes sign-ups. With registry_name set, the
    listing also serves an MCP registry server.json. The tools are
    scanned for prompt injection; high-severity findings refuse the
    publish (422 `mcp_tool_scan_blocked`, with `tool_scan_findings`)
    unless scan_review_reason says why they are safe. behavior_checks
    stores example calls every production deploy must pass.

    Args:
        slug (str):
        body (PutMCPListingRequest): A sold MCP server's listing to publish: the tools are those
            the server lists now.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[MCPListingResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: PutMCPListingRequest,
) -> MCPListingResponse | Problem | None:
    """Publish or refresh a sold MCP server's public listing.

     Publishes the server's title, summary, endpoint and tools as they are
    now; the page shows this snapshot until the next publish, which bumps
    version. The endpoint must be https on the app's own host. The page
    serves while the app takes sign-ups. With registry_name set, the
    listing also serves an MCP registry server.json. The tools are
    scanned for prompt injection; high-severity findings refuse the
    publish (422 `mcp_tool_scan_blocked`, with `tool_scan_findings`)
    unless scan_review_reason says why they are safe. behavior_checks
    stores example calls every production deploy must pass.

    Args:
        slug (str):
        body (PutMCPListingRequest): A sold MCP server's listing to publish: the tools are those
            the server lists now.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        MCPListingResponse | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: PutMCPListingRequest,
) -> Response[MCPListingResponse | Problem]:
    """Publish or refresh a sold MCP server's public listing.

     Publishes the server's title, summary, endpoint and tools as they are
    now; the page shows this snapshot until the next publish, which bumps
    version. The endpoint must be https on the app's own host. The page
    serves while the app takes sign-ups. With registry_name set, the
    listing also serves an MCP registry server.json. The tools are
    scanned for prompt injection; high-severity findings refuse the
    publish (422 `mcp_tool_scan_blocked`, with `tool_scan_findings`)
    unless scan_review_reason says why they are safe. behavior_checks
    stores example calls every production deploy must pass.

    Args:
        slug (str):
        body (PutMCPListingRequest): A sold MCP server's listing to publish: the tools are those
            the server lists now.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[MCPListingResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: PutMCPListingRequest,
) -> MCPListingResponse | Problem | None:
    """Publish or refresh a sold MCP server's public listing.

     Publishes the server's title, summary, endpoint and tools as they are
    now; the page shows this snapshot until the next publish, which bumps
    version. The endpoint must be https on the app's own host. The page
    serves while the app takes sign-ups. With registry_name set, the
    listing also serves an MCP registry server.json. The tools are
    scanned for prompt injection; high-severity findings refuse the
    publish (422 `mcp_tool_scan_blocked`, with `tool_scan_findings`)
    unless scan_review_reason says why they are safe. behavior_checks
    stores example calls every production deploy must pass.

    Args:
        slug (str):
        body (PutMCPListingRequest): A sold MCP server's listing to publish: the tools are those
            the server lists now.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        MCPListingResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            body=body,
        )
    ).parsed
