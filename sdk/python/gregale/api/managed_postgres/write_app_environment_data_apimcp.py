from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ...client import AuthenticatedClient, Client
from ...models.data_apimcp_request import DataAPIMCPRequest
from ...models.data_apimcp_response import DataAPIMCPResponse
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    environment: str,
    *,
    body: DataAPIMCPRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/environments/{environment}/data-api/mcp/write".format(
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> DataAPIMCPResponse | Problem:
    if response.status_code == 200:
        response_200 = DataAPIMCPResponse.from_dict(response.json())

        return response_200

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[DataAPIMCPResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    body: DataAPIMCPRequest,
) -> Response[DataAPIMCPResponse | Problem]:
    """Write data through MCP data tools in a stage

     In the stage, sends an insert, update or write RPC to the app's Data API. An agent key needs a
    person's approval for every request (production category, on any app). Update needs at least one
    filter. Refused with data_api_mcp_read_only when the owner chose --mcp-read-only. An API key needs
    both deploy:write and data:read, because the answer carries the written rows.

    Args:
        slug (str):
        environment (str):
        body (DataAPIMCPRequest): One MCP data tool operation forwarded to the Data API.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DataAPIMCPResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        environment=environment,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    body: DataAPIMCPRequest,
) -> DataAPIMCPResponse | Problem | None:
    """Write data through MCP data tools in a stage

     In the stage, sends an insert, update or write RPC to the app's Data API. An agent key needs a
    person's approval for every request (production category, on any app). Update needs at least one
    filter. Refused with data_api_mcp_read_only when the owner chose --mcp-read-only. An API key needs
    both deploy:write and data:read, because the answer carries the written rows.

    Args:
        slug (str):
        environment (str):
        body (DataAPIMCPRequest): One MCP data tool operation forwarded to the Data API.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DataAPIMCPResponse | Problem
    """

    return sync_detailed(
        slug=slug,
        environment=environment,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    body: DataAPIMCPRequest,
) -> Response[DataAPIMCPResponse | Problem]:
    """Write data through MCP data tools in a stage

     In the stage, sends an insert, update or write RPC to the app's Data API. An agent key needs a
    person's approval for every request (production category, on any app). Update needs at least one
    filter. Refused with data_api_mcp_read_only when the owner chose --mcp-read-only. An API key needs
    both deploy:write and data:read, because the answer carries the written rows.

    Args:
        slug (str):
        environment (str):
        body (DataAPIMCPRequest): One MCP data tool operation forwarded to the Data API.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DataAPIMCPResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        environment=environment,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    body: DataAPIMCPRequest,
) -> DataAPIMCPResponse | Problem | None:
    """Write data through MCP data tools in a stage

     In the stage, sends an insert, update or write RPC to the app's Data API. An agent key needs a
    person's approval for every request (production category, on any app). Update needs at least one
    filter. Refused with data_api_mcp_read_only when the owner chose --mcp-read-only. An API key needs
    both deploy:write and data:read, because the answer carries the written rows.

    Args:
        slug (str):
        environment (str):
        body (DataAPIMCPRequest): One MCP data tool operation forwarded to the Data API.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DataAPIMCPResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            environment=environment,
            client=client,
            body=body,
        )
    ).parsed
