from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ...client import AuthenticatedClient, Client
from ...models.data_apimcp_agents_mode_request import DataAPIMCPAgentsModeRequest
from ...models.data_apimcp_agents_response import DataAPIMCPAgentsResponse
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    body: DataAPIMCPAgentsModeRequest,
    environment: str | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    params: dict[str, Any] = {}

    params["environment"] = environment

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/apps/{slug}/data-api/mcp/agents-mode".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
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
    *,
    client: AuthenticatedClient | Client,
    body: DataAPIMCPAgentsModeRequest,
    environment: str | Unset = UNSET,
) -> Response[DataAPIMCPAgentsResponse | Problem]:
    """Let unlisted agents use MCP data tools, or refuse them

     all keeps the API-wide settings for unlisted agents; only-listed refuses them with
    data_api_mcp_agent_not_listed. Owner keys and sessions are never agents. Needs deploy:write and MFA.

    Args:
        slug (str):
        environment (str | Unset):
        body (DataAPIMCPAgentsModeRequest): Whether unlisted agents may use the MCP data tools.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DataAPIMCPAgentsResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        body=body,
        environment=environment,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: DataAPIMCPAgentsModeRequest,
    environment: str | Unset = UNSET,
) -> DataAPIMCPAgentsResponse | Problem | None:
    """Let unlisted agents use MCP data tools, or refuse them

     all keeps the API-wide settings for unlisted agents; only-listed refuses them with
    data_api_mcp_agent_not_listed. Owner keys and sessions are never agents. Needs deploy:write and MFA.

    Args:
        slug (str):
        environment (str | Unset):
        body (DataAPIMCPAgentsModeRequest): Whether unlisted agents may use the MCP data tools.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DataAPIMCPAgentsResponse | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        body=body,
        environment=environment,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: DataAPIMCPAgentsModeRequest,
    environment: str | Unset = UNSET,
) -> Response[DataAPIMCPAgentsResponse | Problem]:
    """Let unlisted agents use MCP data tools, or refuse them

     all keeps the API-wide settings for unlisted agents; only-listed refuses them with
    data_api_mcp_agent_not_listed. Owner keys and sessions are never agents. Needs deploy:write and MFA.

    Args:
        slug (str):
        environment (str | Unset):
        body (DataAPIMCPAgentsModeRequest): Whether unlisted agents may use the MCP data tools.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DataAPIMCPAgentsResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        body=body,
        environment=environment,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: DataAPIMCPAgentsModeRequest,
    environment: str | Unset = UNSET,
) -> DataAPIMCPAgentsResponse | Problem | None:
    """Let unlisted agents use MCP data tools, or refuse them

     all keeps the API-wide settings for unlisted agents; only-listed refuses them with
    data_api_mcp_agent_not_listed. Owner keys and sessions are never agents. Needs deploy:write and MFA.

    Args:
        slug (str):
        environment (str | Unset):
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
            client=client,
            body=body,
            environment=environment,
        )
    ).parsed
