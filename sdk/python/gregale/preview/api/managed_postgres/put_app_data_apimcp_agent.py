from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ...client import AuthenticatedClient, Client
from ...models.data_apimcp_agent_scope import DataAPIMCPAgentScope
from ...models.data_apimcp_agent_scope_request import DataAPIMCPAgentScopeRequest
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    name: str,
    *,
    body: DataAPIMCPAgentScopeRequest,
    environment: str | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    params: dict[str, Any] = {}

    params["environment"] = environment

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/apps/{slug}/data-api/mcp/agents/{name}".format(
            slug=quote(str(slug), safe=""),
            name=quote(str(name), safe=""),
        ),
        "params": params,
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> DataAPIMCPAgentScope | Problem:
    if response.status_code == 200:
        response_200 = DataAPIMCPAgentScope.from_dict(response.json())

        return response_200

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[DataAPIMCPAgentScope | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
    body: DataAPIMCPAgentScopeRequest,
    environment: str | Unset = UNSET,
) -> Response[DataAPIMCPAgentScope | Problem]:
    """Give an agent connection its own MCP data scope

     Adds or replaces the scope named name for one agent connection (the id
    `gregale mcp connection list` shows; hosted OAuth connections keep it).
    With neither tables nor functions the agent reaches everything; once
    either is given both are allowlists. The agent acts as subject and every
    request carries X-Gregale-Agent, the runtime's gregale_agent claim.
    Needs deploy:write and MFA; agent credentials are refused with
    data_api_mcp_agent_credential. At most 20 scopes per Data API.

    Args:
        slug (str):
        name (str):
        environment (str | Unset):
        body (DataAPIMCPAgentScopeRequest): One agent connection's scope on a Data API's MCP data
            tools. A bare name is in the API's first exposed schema and matches requests naming no
            schema; schema.name matches requests naming that schema.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DataAPIMCPAgentScope | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        name=name,
        body=body,
        environment=environment,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
    body: DataAPIMCPAgentScopeRequest,
    environment: str | Unset = UNSET,
) -> DataAPIMCPAgentScope | Problem | None:
    """Give an agent connection its own MCP data scope

     Adds or replaces the scope named name for one agent connection (the id
    `gregale mcp connection list` shows; hosted OAuth connections keep it).
    With neither tables nor functions the agent reaches everything; once
    either is given both are allowlists. The agent acts as subject and every
    request carries X-Gregale-Agent, the runtime's gregale_agent claim.
    Needs deploy:write and MFA; agent credentials are refused with
    data_api_mcp_agent_credential. At most 20 scopes per Data API.

    Args:
        slug (str):
        name (str):
        environment (str | Unset):
        body (DataAPIMCPAgentScopeRequest): One agent connection's scope on a Data API's MCP data
            tools. A bare name is in the API's first exposed schema and matches requests naming no
            schema; schema.name matches requests naming that schema.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DataAPIMCPAgentScope | Problem
    """

    return sync_detailed(
        slug=slug,
        name=name,
        client=client,
        body=body,
        environment=environment,
    ).parsed


async def asyncio_detailed(
    slug: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
    body: DataAPIMCPAgentScopeRequest,
    environment: str | Unset = UNSET,
) -> Response[DataAPIMCPAgentScope | Problem]:
    """Give an agent connection its own MCP data scope

     Adds or replaces the scope named name for one agent connection (the id
    `gregale mcp connection list` shows; hosted OAuth connections keep it).
    With neither tables nor functions the agent reaches everything; once
    either is given both are allowlists. The agent acts as subject and every
    request carries X-Gregale-Agent, the runtime's gregale_agent claim.
    Needs deploy:write and MFA; agent credentials are refused with
    data_api_mcp_agent_credential. At most 20 scopes per Data API.

    Args:
        slug (str):
        name (str):
        environment (str | Unset):
        body (DataAPIMCPAgentScopeRequest): One agent connection's scope on a Data API's MCP data
            tools. A bare name is in the API's first exposed schema and matches requests naming no
            schema; schema.name matches requests naming that schema.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DataAPIMCPAgentScope | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        name=name,
        body=body,
        environment=environment,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
    body: DataAPIMCPAgentScopeRequest,
    environment: str | Unset = UNSET,
) -> DataAPIMCPAgentScope | Problem | None:
    """Give an agent connection its own MCP data scope

     Adds or replaces the scope named name for one agent connection (the id
    `gregale mcp connection list` shows; hosted OAuth connections keep it).
    With neither tables nor functions the agent reaches everything; once
    either is given both are allowlists. The agent acts as subject and every
    request carries X-Gregale-Agent, the runtime's gregale_agent claim.
    Needs deploy:write and MFA; agent credentials are refused with
    data_api_mcp_agent_credential. At most 20 scopes per Data API.

    Args:
        slug (str):
        name (str):
        environment (str | Unset):
        body (DataAPIMCPAgentScopeRequest): One agent connection's scope on a Data API's MCP data
            tools. A bare name is in the API's first exposed schema and matches requests naming no
            schema; schema.name matches requests naming that schema.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DataAPIMCPAgentScope | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            name=name,
            client=client,
            body=body,
            environment=environment,
        )
    ).parsed
