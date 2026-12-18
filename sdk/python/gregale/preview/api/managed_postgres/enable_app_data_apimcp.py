from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ...client import AuthenticatedClient, Client
from ...models.data_apimcp_settings_request import DataAPIMCPSettingsRequest
from ...models.data_apimcp_settings_response import DataAPIMCPSettingsResponse
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    body: DataAPIMCPSettingsRequest,
    environment: str | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    params: dict[str, Any] = {}

    params["environment"] = environment

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/apps/{slug}/data-api/mcp".format(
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
) -> DataAPIMCPSettingsResponse | Problem:
    if response.status_code == 200:
        response_200 = DataAPIMCPSettingsResponse.from_dict(response.json())

        return response_200

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[DataAPIMCPSettingsResponse | Problem]:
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
    body: DataAPIMCPSettingsRequest,
    environment: str | Unset = UNSET,
) -> Response[DataAPIMCPSettingsResponse | Problem]:
    """Turn MCP data tools on

     Hands Gregale the Data API server key stored in the app's slot m, which
    Gregale seals and sends MCP data tool requests with. `gregale data-api
    configure NAME --mcp on` makes the key, stores its hash in the app's
    settings and calls this route. An agent key needs a person's approval
    (credentials).

    Args:
        slug (str):
        environment (str | Unset):
        body (DataAPIMCPSettingsRequest): Turns MCP data tools on with a Data API server key, an
            optional JWT subject and read-only mode.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DataAPIMCPSettingsResponse | Problem]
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
    body: DataAPIMCPSettingsRequest,
    environment: str | Unset = UNSET,
) -> DataAPIMCPSettingsResponse | Problem | None:
    """Turn MCP data tools on

     Hands Gregale the Data API server key stored in the app's slot m, which
    Gregale seals and sends MCP data tool requests with. `gregale data-api
    configure NAME --mcp on` makes the key, stores its hash in the app's
    settings and calls this route. An agent key needs a person's approval
    (credentials).

    Args:
        slug (str):
        environment (str | Unset):
        body (DataAPIMCPSettingsRequest): Turns MCP data tools on with a Data API server key, an
            optional JWT subject and read-only mode.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DataAPIMCPSettingsResponse | Problem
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
    body: DataAPIMCPSettingsRequest,
    environment: str | Unset = UNSET,
) -> Response[DataAPIMCPSettingsResponse | Problem]:
    """Turn MCP data tools on

     Hands Gregale the Data API server key stored in the app's slot m, which
    Gregale seals and sends MCP data tool requests with. `gregale data-api
    configure NAME --mcp on` makes the key, stores its hash in the app's
    settings and calls this route. An agent key needs a person's approval
    (credentials).

    Args:
        slug (str):
        environment (str | Unset):
        body (DataAPIMCPSettingsRequest): Turns MCP data tools on with a Data API server key, an
            optional JWT subject and read-only mode.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DataAPIMCPSettingsResponse | Problem]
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
    body: DataAPIMCPSettingsRequest,
    environment: str | Unset = UNSET,
) -> DataAPIMCPSettingsResponse | Problem | None:
    """Turn MCP data tools on

     Hands Gregale the Data API server key stored in the app's slot m, which
    Gregale seals and sends MCP data tool requests with. `gregale data-api
    configure NAME --mcp on` makes the key, stores its hash in the app's
    settings and calls this route. An agent key needs a person's approval
    (credentials).

    Args:
        slug (str):
        environment (str | Unset):
        body (DataAPIMCPSettingsRequest): Turns MCP data tools on with a Data API server key, an
            optional JWT subject and read-only mode.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DataAPIMCPSettingsResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            body=body,
            environment=environment,
        )
    ).parsed
