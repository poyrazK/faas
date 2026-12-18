from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.workflow_agent_session import WorkflowAgentSession
from ...types import Response


def _get_kwargs(
    slug: str,
    name: str,
    session: UUID,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "delete",
        "url": "/v1/apps/{slug}/workflows/{name}/agent-sessions/{session}".format(
            slug=quote(str(slug), safe=""),
            name=quote(str(name), safe=""),
            session=quote(str(session), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | WorkflowAgentSession | None:
    if response.status_code == 200:
        response_200 = WorkflowAgentSession.from_dict(response.json())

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
) -> Response[Problem | WorkflowAgentSession]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    name: str,
    session: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | WorkflowAgentSession]:
    """Close a session after its last run finishes.

     Fails with 409 while a run is active; closed sessions keep their history until cleanup. Requires
    agent access, a production app without platform tenants and deploy write scope.

    Args:
        slug (str):
        name (str):
        session (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | WorkflowAgentSession]
    """

    kwargs = _get_kwargs(
        slug=slug,
        name=name,
        session=session,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    name: str,
    session: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | WorkflowAgentSession | None:
    """Close a session after its last run finishes.

     Fails with 409 while a run is active; closed sessions keep their history until cleanup. Requires
    agent access, a production app without platform tenants and deploy write scope.

    Args:
        slug (str):
        name (str):
        session (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | WorkflowAgentSession
    """

    return sync_detailed(
        slug=slug,
        name=name,
        session=session,
        client=client,
    ).parsed


async def asyncio_detailed(
    slug: str,
    name: str,
    session: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | WorkflowAgentSession]:
    """Close a session after its last run finishes.

     Fails with 409 while a run is active; closed sessions keep their history until cleanup. Requires
    agent access, a production app without platform tenants and deploy write scope.

    Args:
        slug (str):
        name (str):
        session (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | WorkflowAgentSession]
    """

    kwargs = _get_kwargs(
        slug=slug,
        name=name,
        session=session,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    name: str,
    session: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | WorkflowAgentSession | None:
    """Close a session after its last run finishes.

     Fails with 409 while a run is active; closed sessions keep their history until cleanup. Requires
    agent access, a production app without platform tenants and deploy write scope.

    Args:
        slug (str):
        name (str):
        session (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | WorkflowAgentSession
    """

    return (
        await asyncio_detailed(
            slug=slug,
            name=name,
            session=session,
            client=client,
        )
    ).parsed
