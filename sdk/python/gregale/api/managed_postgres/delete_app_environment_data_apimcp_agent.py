from http import HTTPStatus
from typing import Any, cast
from urllib.parse import quote

import httpx

from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    environment: str,
    name: str,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "delete",
        "url": "/v1/apps/{slug}/environments/{environment}/data-api/mcp/agents/{name}".format(
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
            name=quote(str(name), safe=""),
        ),
    }

    return _kwargs


def _parse_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> Any | Problem:
    if response.status_code == 204:
        response_204 = cast(Any, None)
        return response_204

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> Response[Any | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    environment: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Any | Problem]:
    """Remove an agent's MCP data scope in a stage

     In the stage, the connection then gets the API-wide settings, or is refused when only listed agents
    may connect. Needs deploy:write and MFA.

    Args:
        slug (str):
        environment (str):
        name (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Any | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        environment=environment,
        name=name,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    environment: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
) -> Any | Problem | None:
    """Remove an agent's MCP data scope in a stage

     In the stage, the connection then gets the API-wide settings, or is refused when only listed agents
    may connect. Needs deploy:write and MFA.

    Args:
        slug (str):
        environment (str):
        name (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Any | Problem
    """

    return sync_detailed(
        slug=slug,
        environment=environment,
        name=name,
        client=client,
    ).parsed


async def asyncio_detailed(
    slug: str,
    environment: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Any | Problem]:
    """Remove an agent's MCP data scope in a stage

     In the stage, the connection then gets the API-wide settings, or is refused when only listed agents
    may connect. Needs deploy:write and MFA.

    Args:
        slug (str):
        environment (str):
        name (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Any | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        environment=environment,
        name=name,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    environment: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
) -> Any | Problem | None:
    """Remove an agent's MCP data scope in a stage

     In the stage, the connection then gets the API-wide settings, or is refused when only listed agents
    may connect. Needs deploy:write and MFA.

    Args:
        slug (str):
        environment (str):
        name (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Any | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            environment=environment,
            name=name,
            client=client,
        )
    ).parsed
