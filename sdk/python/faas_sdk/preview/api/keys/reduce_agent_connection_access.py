from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.reduce_agent_connection_access_body import ReduceAgentConnectionAccessBody
from ...models.reduce_agent_connection_access_response_200 import ReduceAgentConnectionAccessResponse200
from ...types import Response


def _get_kwargs(
    id: UUID,
    *,
    body: ReduceAgentConnectionAccessBody,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "patch",
        "url": "/v1/agent-connections/{id}/access".format(
            id=quote(str(id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ReduceAgentConnectionAccessResponse200 | None:
    if response.status_code == 200:
        response_200 = ReduceAgentConnectionAccessResponse200.from_dict(response.json())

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

    if response.status_code == 409:
        response_409 = Problem.from_dict(response.json())

        return response_409

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | ReduceAgentConnectionAccessResponse200]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ReduceAgentConnectionAccessBody,
) -> Response[Problem | ReduceAgentConnectionAccessResponse200]:
    """Reduce access for a personal hosted agent connection.

     Requires a browser session and recent verification when the owner uses MFA. Only removes authority;
    does not change the connection ID or lifetime. Availability is indicated by access_reduction in the
    connection list.

    Args:
        id (UUID):
        body (ReduceAgentConnectionAccessBody):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReduceAgentConnectionAccessResponse200]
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
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ReduceAgentConnectionAccessBody,
) -> Problem | ReduceAgentConnectionAccessResponse200 | None:
    """Reduce access for a personal hosted agent connection.

     Requires a browser session and recent verification when the owner uses MFA. Only removes authority;
    does not change the connection ID or lifetime. Availability is indicated by access_reduction in the
    connection list.

    Args:
        id (UUID):
        body (ReduceAgentConnectionAccessBody):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReduceAgentConnectionAccessResponse200
    """

    return sync_detailed(
        id=id,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ReduceAgentConnectionAccessBody,
) -> Response[Problem | ReduceAgentConnectionAccessResponse200]:
    """Reduce access for a personal hosted agent connection.

     Requires a browser session and recent verification when the owner uses MFA. Only removes authority;
    does not change the connection ID or lifetime. Availability is indicated by access_reduction in the
    connection list.

    Args:
        id (UUID):
        body (ReduceAgentConnectionAccessBody):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReduceAgentConnectionAccessResponse200]
    """

    kwargs = _get_kwargs(
        id=id,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ReduceAgentConnectionAccessBody,
) -> Problem | ReduceAgentConnectionAccessResponse200 | None:
    """Reduce access for a personal hosted agent connection.

     Requires a browser session and recent verification when the owner uses MFA. Only removes authority;
    does not change the connection ID or lifetime. Availability is indicated by access_reduction in the
    connection list.

    Args:
        id (UUID):
        body (ReduceAgentConnectionAccessBody):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReduceAgentConnectionAccessResponse200
    """

    return (
        await asyncio_detailed(
            id=id,
            client=client,
            body=body,
        )
    ).parsed
