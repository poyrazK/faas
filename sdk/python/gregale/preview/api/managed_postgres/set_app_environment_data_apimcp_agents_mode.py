from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ...client import AuthenticatedClient, Client
from ...models.data_apimcp_agents_mode_request import DataAPIMCPAgentsModeRequest
from ...models.data_apimcp_agents_response import DataAPIMCPAgentsResponse
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    environment: str,
    *,
    body: DataAPIMCPAgentsModeRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/apps/{slug}/environments/{environment}/data-api/mcp/agents-mode".format(
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> DataAPIMCPAgentsResponse | Problem:
    if response.status_code == 200:
        response_200 = DataAPIMCPAgentsResponse.from_dict(response.json())

        return response_200

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[DataAPIMCPAgentsResponse | Problem]:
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
    body: DataAPIMCPAgentsModeRequest,
) -> Response[DataAPIMCPAgentsResponse | Problem]:
    """Let unlisted agents use MCP data tools, or refuse them in a stage

     In the stage, all keeps the API-wide settings for unlisted agents; only-listed refuses them with
    data_api_mcp_agent_not_listed. Owner keys and sessions are never agents. Needs deploy:write and MFA.

    Args:
        slug (str):
        environment (str):
        body (DataAPIMCPAgentsModeRequest): Whether unlisted agents may use the MCP data tools.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DataAPIMCPAgentsResponse | Problem]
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
    body: DataAPIMCPAgentsModeRequest,
) -> DataAPIMCPAgentsResponse | Problem | None:
    """Let unlisted agents use MCP data tools, or refuse them in a stage

     In the stage, all keeps the API-wide settings for unlisted agents; only-listed refuses them with
    data_api_mcp_agent_not_listed. Owner keys and sessions are never agents. Needs deploy:write and MFA.

    Args:
        slug (str):
        environment (str):
        body (DataAPIMCPAgentsModeRequest): Whether unlisted agents may use the MCP data tools.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DataAPIMCPAgentsResponse | Problem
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
    body: DataAPIMCPAgentsModeRequest,
) -> Response[DataAPIMCPAgentsResponse | Problem]:
    """Let unlisted agents use MCP data tools, or refuse them in a stage

     In the stage, all keeps the API-wide settings for unlisted agents; only-listed refuses them with
    data_api_mcp_agent_not_listed. Owner keys and sessions are never agents. Needs deploy:write and MFA.

    Args:
        slug (str):
        environment (str):
        body (DataAPIMCPAgentsModeRequest): Whether unlisted agents may use the MCP data tools.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DataAPIMCPAgentsResponse | Problem]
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
    body: DataAPIMCPAgentsModeRequest,
) -> DataAPIMCPAgentsResponse | Problem | None:
    """Let unlisted agents use MCP data tools, or refuse them in a stage

     In the stage, all keeps the API-wide settings for unlisted agents; only-listed refuses them with
    data_api_mcp_agent_not_listed. Owner keys and sessions are never agents. Needs deploy:write and MFA.

    Args:
        slug (str):
        environment (str):
        body (DataAPIMCPAgentsModeRequest): Whether unlisted agents may use the MCP data tools.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DataAPIMCPAgentsResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            environment=environment,
            client=client,
            body=body,
        )
    ).parsed
